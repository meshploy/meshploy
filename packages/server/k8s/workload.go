package k8s

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// PortSpec describes one port to expose on a K8s Service.
type PortSpec struct {
	Name     string // K8s port name (e.g. "http", "grpc")
	Port     int32  // container port
	IsPublic bool   // include in the NodePort service
	NodePort int32  // existing NodePort to preserve on update; 0 = let K8s assign
}

// ConfigFileMount is one file projected into the container at a path.
type ConfigFileMount struct {
	Path    string // absolute path inside the container
	Content string
}

// WorkloadParams describes a service to deploy.
type WorkloadParams struct {
	// ConfigFiles are rendered into one Secret for this workload and mounted
	// individually by subPath. See applyConfigSecret.
	ConfigFiles []ConfigFileMount

	Name      string // K8s resource name (slug)
	Namespace string // project slug
	Image     string
	Ports     []PortSpec
	Replicas  int32
	Env       []corev1.EnvVar

	// Empty means "use the platform default" - see DefaultResources. A workload
	// with no limit at all is not a lighter workload, it is an unbounded one:
	// it can take the whole node with it, and on the gateway that is the control
	// plane as well.
	CPURequest    string
	CPULimit      string
	MemoryRequest string
	MemoryLimit   string

	// NodeName pins the pod to a specific node (optional).
	NodeName string

	// Optional probes. A startup probe holds the other two back until it has
	// passed once.
	StartupProbe   *corev1.Probe
	LivenessProbe  *corev1.Probe
	ReadinessProbe *corev1.Probe

	// StartSecs is how long the app was given to start, on top of what a
	// rollout is given anyway; 0 when it was given none.
	StartSecs int32

	// User-managed volume mounts (backed by standalone PVCs).
	VolumeMounts []VolumeAttachment

	// ImagePullSecretName is the name of a docker-registry Secret in the same
	// namespace to use as an imagePullSecret. Empty = public image (no auth needed).
	ImagePullSecretName string

	// Command and Args replace the image's ENTRYPOINT and CMD; empty keeps
	// the image's own. They reach the container as written (see literalArgs).
	Command []string
	Args    []string

	// RuntimeClass runs the pod on another container runtime, such as
	// SandboxRuntimeClass; empty is the cluster's default.
	RuntimeClass string

	// Restricted runs the container as a user of its own, without privileges
	// and with a read-only disk but for what is mounted.
	Restricted bool
}

// literalArgs doubles every $, so Kubernetes passes the arguments through as
// written: it would otherwise expand $(VAR) and turn $$ into $, which compose,
// where these usually come from, does not do.
func literalArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = strings.ReplaceAll(a, "$", "$$")
	}
	return out
}

// VolumeAttachment wires a standalone PVC into a container at a given path.
type VolumeAttachment struct {
	PVCName   string // K8s PVC name
	MountPath string
	// ReadOnly is a claim the workload only reads, a model's files.
	ReadOnly bool
}

// ApplyDeployment creates or updates a K8s Deployment.
func ApplyDeployment(ctx context.Context, client kubernetes.Interface, p WorkloadParams) error {
	if err := CheckImage(ctx, client, p.Namespace, p.Image); err != nil {
		return err
	}
	// Applied here rather than at each call site: a service created by hand used
	// to reach the cluster with no resources block at all, so a stack service was
	// capped while an identical hand-made one was unbounded.
	withResourceDefaults(&p)
	replicas := p.Replicas
	if replicas == 0 {
		replicas = 1
	}

	labels, podSpec := workloadPod(p)
	// A service that ran once before and now runs for good leaves its last
	// run's Job behind; it goes, so the name means one thing.
	if err := deleteRunOnceJob(ctx, client, p.Namespace, p.Name); err != nil {
		return err
	}

	desired := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      p.Name,
			Namespace: p.Namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: rolloutStrategy(p),
			// The cluster's own patience is ten minutes, which an app given
			// longer to start would use up before it was ready.
			ProgressDeadlineSeconds: progressDeadline(p),
			Selector:                &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: podAnnotations(p)},
				Spec:       podSpec,
			},
		},
	}

	_, err := client.AppsV1().Deployments(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = client.AppsV1().Deployments(p.Namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	_, err = client.AppsV1().Deployments(p.Namespace).Update(ctx, desired, metav1.UpdateOptions{})
	return err
}

// ConfigHashAnnotation is a hash of a workload's config files on its pod
// template. The files reach the pod from a Secret the template only names, so
// without it a changed file leaves the template as it was and nothing rolls.
const ConfigHashAnnotation = "meshploy.com/config-hash"

// podAnnotations are the annotations on a workload's pod template.
func podAnnotations(p WorkloadParams) map[string]string {
	if len(p.ConfigFiles) == 0 {
		return nil
	}
	h := sha256.New()
	for _, f := range p.ConfigFiles {
		h.Write([]byte(f.Path))
		h.Write([]byte{0})
		h.Write([]byte(f.Content))
		h.Write([]byte{0})
	}
	return map[string]string{ConfigHashAnnotation: hex.EncodeToString(h.Sum(nil))[:16]}
}

// workloadPod is the pod a workload runs, whether a Deployment keeps it up or
// a Job runs it once: the same container, environment, volumes and files.
func workloadPod(p WorkloadParams) (map[string]string, corev1.PodSpec) {
	labels := map[string]string{
		"app":        p.Name,
		"managed-by": "meshploy",
	}

	resources := corev1.ResourceRequirements{}
	if p.CPURequest != "" || p.MemoryRequest != "" {
		resources.Requests = corev1.ResourceList{}
		if p.CPURequest != "" {
			resources.Requests[corev1.ResourceCPU] = resource.MustParse(p.CPURequest)
		}
		if p.MemoryRequest != "" {
			resources.Requests[corev1.ResourceMemory] = resource.MustParse(p.MemoryRequest)
		}
	}
	if p.CPULimit != "" || p.MemoryLimit != "" {
		resources.Limits = corev1.ResourceList{}
		if p.CPULimit != "" {
			resources.Limits[corev1.ResourceCPU] = resource.MustParse(p.CPULimit)
		}
		if p.MemoryLimit != "" {
			resources.Limits[corev1.ResourceMemory] = resource.MustParse(p.MemoryLimit)
		}
	}

	cPorts := make([]corev1.ContainerPort, len(p.Ports))
	for i, sp := range p.Ports {
		cPorts[i] = corev1.ContainerPort{
			Name:          sp.Name,
			ContainerPort: sp.Port,
			Protocol:      corev1.ProtocolTCP,
		}
	}
	container := corev1.Container{
		Name:            p.Name,
		Image:           p.Image,
		ImagePullPolicy: corev1.PullAlways,
		Ports:           cPorts,
		Env:             p.Env,
		Command:         literalArgs(p.Command),
		Args:            literalArgs(p.Args),
		Resources:       resources,
		StartupProbe:    p.StartupProbe,
		LivenessProbe:   p.LivenessProbe,
		ReadinessProbe:  p.ReadinessProbe,
	}
	if p.Restricted {
		user := fetcherUser // reads a model's files as the one that wrote them
		container.SecurityContext = &corev1.SecurityContext{
			RunAsNonRoot: boolPtr(true), RunAsUser: &user, RunAsGroup: &user,
			AllowPrivilegeEscalation: boolPtr(false),
			ReadOnlyRootFilesystem:   boolPtr(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
	}
	var podVolumes []corev1.Volume
	for i, va := range p.VolumeMounts {
		volName := fmt.Sprintf("vol-%d", i)
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name:      volName,
			MountPath: va.MountPath,
			ReadOnly:  va.ReadOnly,
		})
		podVolumes = append(podVolumes, corev1.Volume{
			Name: volName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: va.PVCName},
			},
		})
	}
	// Config files come from one Secret, mounted a file at a time.
	//
	// subPath is what makes this usable: mounting a volume AT a directory
	// replaces its contents, so projecting a config into /etc/zot that way would
	// hide the rest of the directory and, for most images, stop the process
	// starting. subPath places the single file beside what the image ships.
	//
	// The trade is that a subPath mount does not receive updates - it is a copy
	// taken at start - so a changed file reaches a running pod only through new
	// pods. Every path that edits or detaches a config file re-applies, and the
	// pod template carries a hash of the files (podAnnotations), so a re-apply
	// with changed files rolls the pods and one without changes rolls nothing.
	if len(p.ConfigFiles) > 0 {
		const cfgVol = "meshploy-config"
		podVolumes = append(podVolumes, corev1.Volume{
			Name: cfgVol,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: configSecretName(p.Name)},
			},
		})
		for i, cf := range p.ConfigFiles {
			container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
				Name:      cfgVol,
				MountPath: cf.Path,
				SubPath:   configSecretKey(i),
				ReadOnly:  true,
			})
		}
	}

	podSpec := corev1.PodSpec{
		DNSConfig: appDNSConfig(),
		// Kubernetes otherwise injects a variable per service in the namespace,
		// named after it: a service called neo4j gives every container
		// NEO4J_PORT_7687_TCP_PORT and a dozen more. Neo4j reads its own
		// NEO4J_* variables as configuration and refused to start. They are a
		// pre-DNS mechanism nothing here uses, and a namespace full of services
		// makes them a collision waiting for the right name.
		EnableServiceLinks: boolPtr(false),
		Containers:         []corev1.Container{container},
		Volumes:            podVolumes,
	}
	if p.NodeName != "" {
		podSpec.NodeName = p.NodeName
	}
	if p.ImagePullSecretName != "" {
		podSpec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: p.ImagePullSecretName}}
	}
	withRuntime(&podSpec, p.RuntimeClass)

	return labels, podSpec
}

func progressDeadline(p WorkloadParams) *int32 {
	if p.StartSecs <= 0 {
		return nil
	}
	secs := 600 + p.StartSecs
	return &secs
}

// rolloutStrategy decides how a new version replaces the old one.
//
// A workload with a volume is replaced rather than rolled: the default rolling
// update starts the new pod before stopping the old one, and with one replica
// Kubernetes keeps the old pod until the new one is ready. Anything holding a
// single-writer file on that volume then deadlocks, since the new pod cannot
// open what the old one still holds and the old one is never asked to stop.
// Keycloak did exactly this, crash-looping for hours on a locked database while
// the old pod went on serving.
//
// Everything else keeps the rolling update, which is what makes a deploy of a
// stateless service invisible to its callers. A claim that is only read is no
// reason to stop the old pod: both can read it.
//
// A model run as an API (Restricted) is replaced too: a second copy of it asks
// for the model's memory again, which a machine sized for one does not have,
// and the new pod would wait for room the old one never gives back.
func rolloutStrategy(p WorkloadParams) appsv1.DeploymentStrategy {
	if p.Restricted {
		return appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	}
	for _, v := range p.VolumeMounts {
		if !v.ReadOnly {
			return appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		}
	}
	return appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType}
}

// ApplyService creates or updates a ClusterIP Service for the workload.
// All ports are included so any pod in the cluster can reach them via DNS.
func ApplyService(ctx context.Context, client kubernetes.Interface, name, namespace string, ports []PortSpec) error {
	labels := map[string]string{"app": name, "managed-by": "meshploy"}

	svcPorts := make([]corev1.ServicePort, len(ports))
	for i, p := range ports {
		svcPorts[i] = corev1.ServicePort{
			Name:       p.Name,
			Port:       p.Port,
			TargetPort: intstr.FromInt32(p.Port),
			Protocol:   corev1.ProtocolTCP,
		}
	}

	desired := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": name},
			Ports:    svcPorts,
			Type:     corev1.ServiceTypeClusterIP,
		},
	}

	_, err := client.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = client.CoreV1().Services(namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	_, err = client.CoreV1().Services(namespace).Update(ctx, desired, metav1.UpdateOptions{})
	return err
}

// Platform defaults for a workload that specifies none of its own.
//
// The limit is a ceiling, not a reservation: only the request is held against
// the node, so the ceiling is set generously and the request honestly.
//
// It is generous because a runtime sizes itself from the CGROUP LIMIT rather
// than from what it needs. Node derives V8's heap from it, and the JVM its
// max heap, so a tight ceiling does not merely constrain a process - it makes
// the runtime choose a heap too small to work in, and the process aborts inside
// its own limit without ever being marked OOMKilled.
//
// The request reflects what services actually use (measured: 107-180Mi for a
// typical app), so the scheduler's view stays close to reality. A request set
// far below real usage is how a node ends up overcommitted and evicting pods
// that did nothing wrong.
const (
	DefaultCPURequest    = "100m"
	DefaultCPULimit      = "1000m"
	DefaultMemoryRequest = "256Mi"
	DefaultMemoryLimit   = "1Gi"
)

// withResourceDefaults fills in any resource field the caller left empty.
func withResourceDefaults(p *WorkloadParams) {
	if p.CPURequest == "" {
		p.CPURequest = DefaultCPURequest
	}
	if p.CPULimit == "" {
		p.CPULimit = DefaultCPULimit
	}
	if p.MemoryRequest == "" {
		p.MemoryRequest = DefaultMemoryRequest
	}
	if p.MemoryLimit == "" {
		p.MemoryLimit = DefaultMemoryLimit
	}
}

// ApplyAliasService publishes a second ClusterIP Service for an existing
// workload under a different name, selecting the same pods.
//
// A managed database's Deployment carries a random suffix, so its Service is
// "umami-db-5e9871" while a compose spec addresses it as "umami-db" - the name
// the author wrote, and the name compose semantics promise will resolve. Without
// an alias that hostname does not exist in the cluster, and because an unmatched
// name falls through to the mesh search domain it resolves to the gateway's
// public address rather than failing, so the app connects to the wrong host and
// reports itself healthy.
//
// The existing ClusterIP and resourceVersion are carried over on update: both
// are immutable-or-required on a Service, and omitting them makes the update
// rejected rather than applied.
func ApplyAliasService(ctx context.Context, client kubernetes.Interface, aliasName, targetName, namespace string, ports []PortSpec) error {
	svcPorts := make([]corev1.ServicePort, len(ports))
	for i, p := range ports {
		svcPorts[i] = corev1.ServicePort{
			Name:       p.Name,
			Port:       p.Port,
			TargetPort: intstr.FromInt32(p.Port),
			Protocol:   corev1.ProtocolTCP,
		}
	}
	desired := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      aliasName,
			Namespace: namespace,
			Labels: map[string]string{
				"app":            targetName,
				"managed-by":     "meshploy",
				"meshploy-alias": "true",
			},
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": targetName},
			Ports:    svcPorts,
			Type:     corev1.ServiceTypeClusterIP,
		},
	}

	existing, err := client.CoreV1().Services(namespace).Get(ctx, aliasName, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = client.CoreV1().Services(namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	// Never rewrite a Service this did not create: an alias that collided with a
	// real service would silently take over its name.
	if existing.Labels["meshploy-alias"] != "true" {
		return nil
	}
	desired.ResourceVersion = existing.ResourceVersion
	desired.Spec.ClusterIP = existing.Spec.ClusterIP
	_, err = client.CoreV1().Services(namespace).Update(ctx, desired, metav1.UpdateOptions{})
	return err
}

// ApplyNameService publishes a workload under a name the way Docker's network
// does: a headless Service, so the name resolves straight to the pods and any
// port they listen on answers, declared or not, and to pods not yet ready, so
// a process can resolve its own name while it starts. A stack's services reach
// each other like this, since a compose file never has to declare the ports
// one service uses to reach another.
//
// whenReady keeps a pod out of the name until it is ready, for an app that
// says when that is.
//
// alias marks a further name for the same pods, which PruneAliasServices can
// later remove. A Service already under this name that is not headless is
// replaced: its cluster IP cannot be taken away in place.
func ApplyNameService(ctx context.Context, client kubernetes.Interface, name, target, namespace string, ports []PortSpec, alias, whenReady bool) error {
	labels := map[string]string{"app": target, "managed-by": "meshploy"}
	if alias {
		labels["meshploy-alias"] = "true"
	}
	svcPorts := make([]corev1.ServicePort, len(ports))
	for i, p := range ports {
		svcPorts[i] = corev1.ServicePort{Name: p.Name, Port: p.Port, TargetPort: intstr.FromInt32(p.Port), Protocol: corev1.ProtocolTCP}
	}
	desired := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Selector:                 map[string]string{"app": target},
			Ports:                    svcPorts,
			ClusterIP:                corev1.ClusterIPNone,
			PublishNotReadyAddresses: !whenReady,
		},
	}
	services := client.CoreV1().Services(namespace)
	existing, err := services.Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = services.Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	// Never take over a Service this did not make for the same pods: an alias
	// colliding with another workload's name would silently steal it.
	if existing.Labels["managed-by"] != "meshploy" || existing.Labels["app"] != target {
		if alias {
			return nil
		}
		return fmt.Errorf("service %s already exists for something else", name)
	}
	if existing.Spec.ClusterIP != corev1.ClusterIPNone {
		if err := services.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
			return err
		}
		_, err = services.Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	desired.ResourceVersion = existing.ResourceVersion
	_, err = services.Update(ctx, desired, metav1.UpdateOptions{})
	return err
}

// PruneAliasServices removes the alias Services of target that are no longer
// wanted.
func PruneAliasServices(ctx context.Context, client kubernetes.Interface, target, namespace string, keep []string) error {
	services := client.CoreV1().Services(namespace)
	list, err := services.List(ctx, metav1.ListOptions{LabelSelector: "meshploy-alias=true,app=" + target})
	if err != nil {
		return err
	}
	for _, svc := range list.Items {
		if slices.Contains(keep, svc.Name) {
			continue
		}
		if err := services.Delete(ctx, svc.Name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// DatabaseWorkloadParams describes a managed-database workload.
type DatabaseWorkloadParams struct {
	Name      string // K8s resource name (slug)
	Namespace string
	Image     string
	Port      int32
	Env       []corev1.EnvVar
	Args      []string // replaces the image's default arguments; nil keeps them
	StorageGB int      // PVC size in GiB
	DataPath  string   // mount path inside container
	NodeName  string   // "" = auto-schedule

	LivenessProbe  *corev1.Probe
	ReadinessProbe *corev1.Probe

	// RuntimeClass: see WorkloadParams.
	RuntimeClass string
}

// ApplyDatabaseDeployment creates-or-updates a PVC and Deployment for a managed database.
func ApplyDatabaseDeployment(ctx context.Context, client kubernetes.Interface, p DatabaseWorkloadParams) error {
	if err := CheckImage(ctx, client, p.Namespace, p.Image); err != nil {
		return err
	}
	pvcName := p.Name + "-data"
	storageGB := p.StorageGB
	if storageGB == 0 {
		storageGB = 10
	}

	// Ensure the data PVC exists. A database pinned to a node skips the
	// scheduler, and node-local storage makes a volume only once the scheduler
	// has placed a pod or the claim names its node, so the claim names it. A
	// claim still waiting for its volume is given the node too; once bound,
	// its data stays where it is.
	claims := client.CoreV1().PersistentVolumeClaims(p.Namespace)
	existing, err := claims.Get(ctx, pvcName, metav1.GetOptions{})
	// A reset has just deleted it: it stays until the old pod has let go.
	if err == nil && existing.DeletionTimestamp != nil {
		if err := waitClaimGone(ctx, client, p.Namespace, pvcName); err != nil {
			return err
		}
		existing, err = claims.Get(ctx, pvcName, metav1.GetOptions{})
	}
	if err == nil && p.NodeName != "" && existing.Spec.VolumeName == "" &&
		existing.Annotations[SelectedNodeAnnotation] != p.NodeName {
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}
		existing.Annotations[SelectedNodeAnnotation] = p.NodeName
		if _, err := claims.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("pin database PVC to %s: %w", p.NodeName, err)
		}
	}
	if k8serrors.IsNotFound(err) {
		qty := resource.MustParse(fmt.Sprintf("%dGi", storageGB))
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      pvcName,
				Namespace: p.Namespace,
				Labels:    map[string]string{"app": p.Name, "managed-by": "meshploy"},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: qty},
				},
			},
		}
		if p.NodeName != "" {
			pvc.Annotations = map[string]string{SelectedNodeAnnotation: p.NodeName}
		}
		if _, err = claims.Create(ctx, pvc, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("create database PVC: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("check database PVC: %w", err)
	}

	labels := map[string]string{"app": p.Name, "managed-by": "meshploy"}
	replicas := int32(1)
	dbContainer := corev1.Container{
		Name:            p.Name,
		Image:           p.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Ports:           []corev1.ContainerPort{{ContainerPort: p.Port, Protocol: corev1.ProtocolTCP}},
		Env:             p.Env,
		Args:            p.Args,
		VolumeMounts: []corev1.VolumeMount{
			{Name: "data", MountPath: p.DataPath},
		},
		LivenessProbe:  p.LivenessProbe,
		ReadinessProbe: p.ReadinessProbe,
	}
	podSpec := corev1.PodSpec{
		// No legacy service-link variables: see ApplyDeployment.
		EnableServiceLinks: boolPtr(false),
		Containers:         []corev1.Container{dbContainer},
		Volumes: []corev1.Volume{
			{
				Name: "data",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvcName},
				},
			},
		},
	}
	if p.NodeName != "" {
		podSpec.NodeName = p.NodeName
	}
	withRuntime(&podSpec, p.RuntimeClass)

	desired := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			// The old server stops before the new one starts. Two on the same
			// data corrupt it: each runs as process 1 of its own container, so
			// Postgres takes the other's lock file for its own leftover.
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}

	_, err = client.AppsV1().Deployments(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = client.AppsV1().Deployments(p.Namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	_, err = client.AppsV1().Deployments(p.Namespace).Update(ctx, desired, metav1.UpdateOptions{})
	return err
}

// DeleteDatabasePVC removes the data PVC for a database workload.
// The PVC is recreated on the next provision (used for reset/wipe).
func DeleteDatabasePVC(ctx context.Context, client kubernetes.Interface, name, namespace string) error {
	err := client.CoreV1().PersistentVolumeClaims(namespace).Delete(ctx, name+"-data", metav1.DeleteOptions{})
	if err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("delete database PVC: %w", err)
	}
	return nil
}

// GetNodePort reads the NodePort a workload's public port is exposed on, or 0
// when there is no such Service or port.
//
// The assignment is made by the cluster and only mirrored into the database
// afterwards, so the cluster is the authority. When the two disagree - a deploy
// that assigned the port but failed before recording it, or a service deployed
// by an older version - this is where the real answer is.
func GetNodePort(ctx context.Context, client kubernetes.Interface, name, namespace string, port int32) (int32, error) {
	if client == nil {
		return 0, nil
	}
	svc, err := client.CoreV1().Services(namespace).Get(ctx, name+"-nodeport", metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get nodeport service for %s: %w", name, err)
	}
	for _, p := range svc.Spec.Ports {
		if p.Port == port {
			return p.NodePort, nil
		}
	}
	return 0, nil
}

// ApplyNodePortService creates-or-updates a NodePort Service for public ports only.
// Returns a map of port name → assigned NodePort so callers can persist them.
func ApplyNodePortService(ctx context.Context, client kubernetes.Interface, name, namespace string, ports []PortSpec) (map[string]int32, error) {
	npName := name + "-nodeport"
	labels := map[string]string{"app": name, "managed-by": "meshploy"}

	var publicPorts []PortSpec
	for _, p := range ports {
		if p.IsPublic {
			publicPorts = append(publicPorts, p)
		}
	}

	// No public ports - delete the NodePort service if it exists.
	if len(publicPorts) == 0 {
		err := client.CoreV1().Services(namespace).Delete(ctx, npName, metav1.DeleteOptions{})
		if err != nil && !k8serrors.IsNotFound(err) {
			return nil, fmt.Errorf("delete nodeport service: %w", err)
		}
		return map[string]int32{}, nil
	}

	svcPorts := make([]corev1.ServicePort, len(publicPorts))
	for i, p := range publicPorts {
		svcPorts[i] = corev1.ServicePort{
			Name:       p.Name,
			Port:       p.Port,
			TargetPort: intstr.FromInt32(p.Port),
			Protocol:   corev1.ProtocolTCP,
			NodePort:   p.NodePort, // 0 = let K8s assign; non-zero = preserve
		}
	}

	desired := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      npName,
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": name},
			Ports:    svcPorts,
			Type:     corev1.ServiceTypeNodePort,
		},
	}

	existing, err := client.CoreV1().Services(namespace).Get(ctx, npName, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		created, err := client.CoreV1().Services(namespace).Create(ctx, desired, metav1.CreateOptions{})
		if err != nil {
			return nil, err
		}
		return extractNodePorts(created.Spec.Ports), nil
	}
	if err != nil {
		return nil, err
	}

	// Preserve existing NodePorts by name so they don't change on update - but
	// only where the caller asks for none. A non-zero request is a deliberate
	// choice (an operator naming the port a database should answer on), and
	// preserving over it would make that port impossible to change.
	existingNPs := extractNodePorts(existing.Spec.Ports)
	for i, sp := range desired.Spec.Ports {
		if sp.NodePort != 0 {
			continue
		}
		if np, ok := existingNPs[sp.Name]; ok {
			desired.Spec.Ports[i].NodePort = np
		}
	}

	updated, err := client.CoreV1().Services(namespace).Update(ctx, desired, metav1.UpdateOptions{})
	if err != nil {
		return nil, err
	}
	return extractNodePorts(updated.Spec.Ports), nil
}

func extractNodePorts(ports []corev1.ServicePort) map[string]int32 {
	m := make(map[string]int32, len(ports))
	for _, p := range ports {
		m[p.Name] = p.NodePort
	}
	return m
}

// ScaleDeployment sets the replica count on an existing Deployment.
// If the Deployment does not exist (not yet deployed) the call is a no-op.
// The scale carries the Deployment's version, which its controller moves on
// every status change, so a write that loses that race reads it again.
func ScaleDeployment(ctx context.Context, client kubernetes.Interface, name, namespace string, replicas int32) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		scale, err := client.AppsV1().Deployments(namespace).GetScale(ctx, name, metav1.GetOptions{})
		if k8serrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("get scale: %w", err)
		}
		scale.Spec.Replicas = replicas
		_, err = client.AppsV1().Deployments(namespace).UpdateScale(ctx, name, scale, metav1.UpdateOptions{})
		return err
	})
}

// SetDeploymentNode updates the node pin on a live Deployment's pod template.
// Changing the template triggers a rollout, so the change takes effect without a
// full redeploy. An empty nodeName clears the pin and returns the workload to
// normal scheduling. No-op when the Deployment does not exist yet.
func SetDeploymentNode(ctx context.Context, client kubernetes.Interface, name, namespace, nodeName string) error {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		dep, err := client.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if k8serrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if dep.Spec.Template.Spec.NodeName == nodeName {
			return nil
		}
		dep.Spec.Template.Spec.NodeName = nodeName
		_, err = client.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
		return err
	})
	if err != nil {
		return fmt.Errorf("update deployment node: %w", err)
	}
	return nil
}

// DeploymentState is the cluster's view of a workload, used to reconcile the
// status stored on a service row against what is actually running.
type DeploymentState struct {
	Exists    bool
	Replicas  int32 // spec.replicas — 0 means scaled down
	Available int32 // status.availableReplicas
	// Stalled is true when K8s gave up making progress (ProgressDeadlineExceeded),
	// e.g. an image that cannot be pulled or a pod that cannot be scheduled, or
	// when the namespace's quota refuses its pods (QuotaRefusal).
	Stalled bool
}

// GetDeploymentState reads a Deployment's replica counts and progress condition.
// A missing Deployment is reported via Exists rather than as an error.
func GetDeploymentState(ctx context.Context, client kubernetes.Interface, name, namespace string) (DeploymentState, error) {
	dep, err := client.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return DeploymentState{}, nil
	}
	if err != nil {
		return DeploymentState{}, fmt.Errorf("get deployment: %w", err)
	}
	st := DeploymentState{
		Exists:    true,
		Available: dep.Status.AvailableReplicas,
	}
	if dep.Spec.Replicas != nil {
		st.Replicas = *dep.Spec.Replicas
	}
	for _, c := range dep.Status.Conditions {
		if c.Type == appsv1.DeploymentProgressing &&
			c.Status == corev1.ConditionFalse &&
			c.Reason == "ProgressDeadlineExceeded" {
			st.Stalled = true
		}
	}
	if QuotaRefusal(dep) != "" {
		st.Stalled = true
	}
	return st, nil
}

// PodInfo is a summarised view of a running pod for the UI.
type PodInfo struct {
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Ready     bool   `json:"ready"`
	Restarts  int32  `json:"restarts"`
	NodeName  string `json:"node_name"`
	StartedAt string `json:"started_at"` // RFC3339, empty if not yet started

	// App is the pod's app label: the service it runs for.
	App string `json:"-"`
	// Why the container last stopped, when it has (OOMKilled, Error, ...),
	// its exit code, and when.
	LastReason     string     `json:"last_reason,omitempty"`
	LastExitCode   int32      `json:"last_exit_code,omitempty"`
	LastFinishedAt *time.Time `json:"last_finished_at,omitempty"`
	// Why it is not running now, when it is waiting (CrashLoopBackOff,
	// ImagePullBackOff, CreateContainerConfigError, ...), and the message.
	WaitingReason  string `json:"waiting_reason,omitempty"`
	WaitingMessage string `json:"waiting_message,omitempty"`
	// RunningSince is when the container now running started, nil while it
	// is not running: how long it has stayed up since its last exit.
	RunningSince *time.Time `json:"running_since,omitempty"`
	// MemoryLimit is the container's memory limit as set (e.g. "512Mi").
	MemoryLimit string `json:"memory_limit,omitempty"`
	// RuntimeClass is the runtime the pod runs on: SandboxRuntimeClass for a
	// sandboxed pod, empty for the host's kernel.
	RuntimeClass string `json:"runtime_class,omitempty"`
}

// ListServicePods returns all pods for a given app label in the namespace,
// sorted by creation timestamp (newest first).
func ListServicePods(ctx context.Context, client kubernetes.Interface, namespace, appLabel string) ([]PodInfo, error) {
	list, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("app=%s,managed-by=meshploy", appLabel),
	})
	if err != nil {
		return nil, err
	}
	return podInfos(list.Items), nil
}

// ListManagedPods returns every pod Meshploy runs in a namespace, each with
// the service (app label) it belongs to: one call for a whole project.
func ListManagedPods(ctx context.Context, client kubernetes.Interface, namespace string) ([]PodInfo, error) {
	list, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "managed-by=meshploy"})
	if err != nil {
		return nil, err
	}
	return podInfos(list.Items), nil
}

func podInfos(items []corev1.Pod) []PodInfo {
	pods := make([]PodInfo, 0, len(items))
	for _, p := range items {
		info := PodInfo{
			Name:     p.Name,
			Phase:    string(p.Status.Phase),
			NodeName: p.Spec.NodeName,
			App:      p.Labels["app"],
		}
		if p.Spec.RuntimeClassName != nil {
			info.RuntimeClass = *p.Spec.RuntimeClassName
		}
		for _, cs := range p.Status.ContainerStatuses {
			info.Restarts += cs.RestartCount
			if cs.Ready {
				info.Ready = true
			}
			if t := cs.LastTerminationState.Terminated; t != nil {
				info.LastReason, info.LastExitCode = t.Reason, t.ExitCode
				if !t.FinishedAt.IsZero() {
					at := t.FinishedAt.UTC()
					info.LastFinishedAt = &at
				}
			}
			if w := cs.State.Waiting; w != nil {
				info.WaitingReason, info.WaitingMessage = w.Reason, w.Message
			}
			if r := cs.State.Running; r != nil && !r.StartedAt.IsZero() {
				at := r.StartedAt.UTC()
				info.RunningSince = &at
			}
		}
		if len(p.Spec.Containers) > 0 {
			if m, ok := p.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory]; ok {
				info.MemoryLimit = m.String()
			}
		}
		if p.Status.StartTime != nil {
			info.StartedAt = p.Status.StartTime.UTC().Format("2006-01-02T15:04:05Z")
		}
		pods = append(pods, info)
	}
	return pods
}

// EnsureRegistryPullSecret creates or updates a docker-registry Secret in the
// given namespace. The secret is named `name` and holds credentials for `server`.
// Call this before ApplyDeployment when the image is in a private registry.
func EnsureRegistryPullSecret(ctx context.Context, client kubernetes.Interface, namespace, name, server, username, password string) error {
	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	dockerConfig := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, server, auth)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{"managed-by": "meshploy"},
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{
			corev1.DockerConfigJsonKey: []byte(dockerConfig),
		},
	}
	_, err := client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = client.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	_, err = client.CoreV1().Secrets(namespace).Update(ctx, secret, metav1.UpdateOptions{})
	return err
}

// DeleteWorkload removes the Deployment and Service for a service.
func DeleteWorkload(ctx context.Context, client kubernetes.Interface, name, namespace string) error {
	dp := client.AppsV1().Deployments(namespace)
	if err := dp.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("delete deployment: %w", err)
	}
	svc := client.CoreV1().Services(namespace)
	if err := svc.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("delete service: %w", err)
	}
	if err := deleteRunOnceJob(ctx, client, namespace, name); err != nil {
		return fmt.Errorf("delete last run: %w", err)
	}
	// The further names a stack's service answered to go with it.
	if err := PruneAliasServices(ctx, client, name, namespace, nil); err != nil {
		return fmt.Errorf("delete alias services: %w", err)
	}
	return nil
}

// RunOnce runs a workload to completion as a Job, for a service that does its
// work and exits - a migration, a topic created before the services that use
// it - which a Deployment would restart forever. Its last run is replaced, and
// a Deployment of the same name is removed: the service changed from running
// for good to running once. retries is how many times a failed run is tried
// again; 0 runs it exactly once.
func RunOnce(ctx context.Context, client kubernetes.Interface, p WorkloadParams, retries int32) error {
	if err := CheckImage(ctx, client, p.Namespace, p.Image); err != nil {
		return err
	}
	withResourceDefaults(&p)
	labels, podSpec := workloadPod(p)
	podSpec.RestartPolicy = corev1.RestartPolicyNever
	for i := range podSpec.Containers {
		// Probes judge something meant to stay up; a run judges itself by its
		// exit code.
		podSpec.Containers[i].StartupProbe = nil
		podSpec.Containers[i].LivenessProbe = nil
		podSpec.Containers[i].ReadinessProbe = nil
	}
	if err := client.AppsV1().Deployments(p.Namespace).Delete(ctx, p.Name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("remove deployment: %w", err)
	}
	if err := deleteRunOnceJob(ctx, client, p.Namespace, p.Name); err != nil {
		return err
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace,
			Labels: map[string]string{"app": p.Name, "managed-by": "meshploy", "meshploy-run-once": "true"}},
		Spec: batchv1.JobSpec{
			BackoffLimit: &retries,
			Template:     corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: podAnnotations(p)}, Spec: podSpec},
		},
	}
	_, err := client.BatchV1().Jobs(p.Namespace).Create(ctx, job, metav1.CreateOptions{})
	return err
}

// deleteRunOnceJob removes a workload's run-once Job and its pods, and waits
// for the name to be free: a Job is deleted in the background, and creating the
// next run under a name still being deleted is refused.
func deleteRunOnceJob(ctx context.Context, client kubernetes.Interface, namespace, name string) error {
	jobs := client.BatchV1().Jobs(namespace)
	existing, err := jobs.Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.Labels["meshploy-run-once"] != "true" {
		return nil // not ours to remove
	}
	bg := metav1.DeletePropagationBackground
	if err := jobs.Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg}); err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("remove last run: %w", err)
	}
	for i := 0; i < 60; i++ {
		if _, err := jobs.Get(ctx, name, metav1.GetOptions{}); k8serrors.IsNotFound(err) {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("the last run of %s is still being removed", name)
}
