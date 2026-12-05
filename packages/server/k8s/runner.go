package k8s

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// A CI runner is a Job of one pod in a namespace of its own, apart from the
// projects: it takes none of their quota or secrets, and one pool serves every
// project's repositories. It runs one job, then exits, and the Job is reaped.

// RunnerNamespace holds every pool's runners.
const RunnerNamespace = "meshploy-runners"

// Labels on a runner, so the controller finds a pool's runners by selector:
// what runs is read from the cluster, never counted by hand.
const (
	RunnerPoolLabel = "meshploy.com/runner-pool"
	RunnerNameLabel = "meshploy.com/runner"
	runnerApp       = "meshploy-runner"
	// RunnerIDAnnotation is GitHub's id for the runner, so one that never
	// took a job can be unregistered when its Job is removed.
	RunnerIDAnnotation = "meshploy.com/runner-id"
	runnerPullApp      = "meshploy-runner-pull"
)

// DefaultRunnerImage is GitHub's runner, pinned by digest: it registers
// runners into an organisation, so an upstream tag that moved silently would
// be a way into CI.
const DefaultRunnerImage = "ghcr.io/actions/actions-runner:2.338.2@sha256:6d0b2d80d80f143f77dcb676e50920100bbb547e39e883454d57f45ab8c31300"

// runnerJITEnv carries the runner's single-use config, its only credential.
// It sits in the Job's spec, readable by whoever may read Jobs in the runners'
// namespace; it registers one runner, once, and is spent within seconds.
const runnerJITEnv = "ACTIONS_RUNNER_INPUT_JITCONFIG"

// RunnerParams is one runner to start.
type RunnerParams struct {
	// Name is the runner's name, registered with GitHub through its config,
	// and the Job's.
	Name   string
	PoolID string
	Image  string // empty is DefaultRunnerImage
	// JITConfig is the encoded single-use config from GitHub, and RunnerID
	// the runner it registers.
	JITConfig string
	RunnerID  int64
	// Nodes are the machines the runner may go to, any in the cluster; the
	// scheduler picks among them by room. Empty is every machine that builds
	// (the builder label), since CI is build work: builds-only machines and
	// those that build and run apps.
	Nodes        []string
	RuntimeClass string
	Size         RunnerSize
}

// RunnerSize is what a runner reserves on its machine, so jobs never fight
// for CPU: the scheduler places a runner only where its size is free. It may
// use twice its CPU while the machine has it spare; its memory is capped at
// its size, so one job cannot starve the machine.
type RunnerSize struct {
	Name      string
	CPUMilli  int64
	MemoryMiB int64
}

// The sizes a pool may choose.
var RunnerSizes = map[string]RunnerSize{
	"small":    {Name: "small", CPUMilli: 1000, MemoryMiB: 2048},
	"standard": {Name: "standard", CPUMilli: 2000, MemoryMiB: 4096},
	"large":    {Name: "large", CPUMilli: 4000, MemoryMiB: 8192},
}

// SizeOf is the named size, standard for a name it does not know.
func SizeOf(name string) RunnerSize {
	if s, ok := RunnerSizes[name]; ok {
		return s
	}
	return RunnerSizes["standard"]
}

// runnerDiskLimit bounds what a job may write.
const runnerDiskLimit = "20Gi"

// runnerJob is the Job for p. Nothing reaches it from the API but the config:
// no service account token, no service links, no host access.
func runnerResources(size RunnerSize) corev1.ResourceRequirements {
	if size.CPUMilli == 0 {
		size = SizeOf("")
	}
	mem := resource.NewQuantity(size.MemoryMiB<<20, resource.BinarySI)
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    *resource.NewMilliQuantity(size.CPUMilli, resource.DecimalSI),
			corev1.ResourceMemory: *mem,
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:              *resource.NewMilliQuantity(2*size.CPUMilli, resource.DecimalSI),
			corev1.ResourceMemory:           *mem,
			corev1.ResourceEphemeralStorage: resource.MustParse(runnerDiskLimit),
		},
	}
}

func runnerJob(p RunnerParams) *batchv1.Job {
	image := p.Image
	if image == "" {
		image = DefaultRunnerImage
	}
	backoff := int32(0)
	ttl := int32(3600)
	// A job GitHub never gave this runner, or one that hangs, ends here; a
	// workflow job's own timeout is 6 hours on GitHub's runners too.
	deadline := int64(6*60*60 + 15*60)
	labels := map[string]string{
		"app":           runnerApp,
		"managed-by":    "meshploy",
		RunnerPoolLabel: p.PoolID,
		RunnerNameLabel: p.Name,
	}
	spec := corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyNever,
		AutomountServiceAccountToken:  boolPtr(false),
		EnableServiceLinks:            boolPtr(false),
		ActiveDeadlineSeconds:         &deadline,
		TerminationGracePeriodSeconds: int64Ptr(30),
		Containers: []corev1.Container{{
			Name:            "runner",
			Image:           image,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{"/home/runner/run.sh"},
			Args:            []string{"--jitconfig", "$(" + runnerJITEnv + ")"},
			Env:             []corev1.EnvVar{{Name: runnerJITEnv, Value: p.JITConfig}},
			WorkingDir:      "/home/runner",
			Resources:       runnerResources(p.Size),
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: boolPtr(false),
				RunAsNonRoot:             boolPtr(true),
				// The image's runner user, by number: a named user cannot be
				// checked as not root before the container starts.
				RunAsUser:    int64Ptr(1001),
				Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
		}},
	}
	withRuntime(&spec, p.RuntimeClass)
	spec.Tolerations = []corev1.Toleration{builderToleration()}
	if len(p.Nodes) == 0 {
		spec.NodeSelector = map[string]string{BuilderNodeLabel: BuilderNodeValue}
	} else {
		spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
				MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpIn, Values: p.Nodes}},
			}}},
		}}
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: RunnerNamespace, Labels: labels,
			Annotations: map[string]string{RunnerIDAnnotation: strconv.FormatInt(p.RunnerID, 10)}},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       spec,
			},
		},
	}
}

// StartRunner creates a runner's Job, and its namespace the first time.
func StartRunner(ctx context.Context, client kubernetes.Interface, p RunnerParams) error {
	if p.Name == "" || p.PoolID == "" || p.JITConfig == "" {
		return fmt.Errorf("a runner needs a name, a pool and a config")
	}
	if err := EnsureNamespace(ctx, client, RunnerNamespace); err != nil {
		return fmt.Errorf("namespace: %w", err)
	}
	_, err := client.BatchV1().Jobs(RunnerNamespace).Create(ctx, runnerJob(p), metav1.CreateOptions{})
	return err
}

// PoolRunners lists a pool's runner Jobs, finished ones included until they
// are reaped.
func PoolRunners(ctx context.Context, client kubernetes.Interface, poolID string) ([]batchv1.Job, error) {
	list, err := client.BatchV1().Jobs(RunnerNamespace).List(ctx, metav1.ListOptions{LabelSelector: RunnerPoolLabel + "=" + poolID})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// LiveRunner is a pool's runner pod as the cluster sees it now.
type LiveRunner struct {
	Name    string
	Node    string
	Running bool // its container is up; else it is still being placed or started
	Created time.Time
}

// PoolLiveRunners lists a pool's runner pods that have not finished, oldest
// first.
func PoolLiveRunners(ctx context.Context, client kubernetes.Interface, poolID string) ([]LiveRunner, error) {
	pods, err := client.CoreV1().Pods(RunnerNamespace).List(ctx, metav1.ListOptions{LabelSelector: RunnerPoolLabel + "=" + poolID})
	if err != nil {
		return nil, err
	}
	var out []LiveRunner
	for _, pod := range pods.Items {
		if pod.Status.Phase != corev1.PodPending && pod.Status.Phase != corev1.PodRunning {
			continue
		}
		running := pod.Status.Phase == corev1.PodRunning
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Running == nil {
				running = false
			}
		}
		out = append(out, LiveRunner{Name: pod.Labels[RunnerNameLabel], Node: pod.Spec.NodeName, Running: running, Created: pod.CreationTimestamp.Time})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

// RunnerNode is the machine a runner's pod was placed on, empty until it is.
func RunnerNode(ctx context.Context, client kubernetes.Interface, runnerName string) string {
	pods, err := client.CoreV1().Pods(RunnerNamespace).List(ctx, metav1.ListOptions{LabelSelector: RunnerNameLabel + "=" + runnerName})
	if err != nil || len(pods.Items) == 0 {
		return ""
	}
	return pods.Items[0].Spec.NodeName
}

// DeletePoolRunners removes every runner of a pool, running or not, one by
// one: a cluster agent allows deleting a named Job, not a whole collection.
func DeletePoolRunners(ctx context.Context, client kubernetes.Interface, poolID string) error {
	jobs, err := PoolRunners(ctx, client, poolID)
	if err != nil {
		return err
	}
	bg := metav1.DeletePropagationBackground
	for _, j := range jobs {
		err := client.BatchV1().Jobs(RunnerNamespace).Delete(ctx, j.Name, metav1.DeleteOptions{PropagationPolicy: &bg})
		if err != nil && !k8serrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// RunnerState is what a runner Job is doing, read from its status.
type RunnerState int

const (
	RunnerActive   RunnerState = iota // waiting for a machine, starting, or running
	RunnerFinished                    // exited after its job
	RunnerFailed                      // failed, never or during its job
)

// StateOf reads a runner Job's state.
func StateOf(j batchv1.Job) RunnerState {
	switch {
	case j.Status.Failed > 0:
		return RunnerFailed
	case j.Status.Succeeded > 0 || j.Status.CompletionTime != nil:
		return RunnerFinished
	}
	return RunnerActive
}

// RunnerFailure is why a pool's runner pods did not start, in Kubernetes'
// words (an image that cannot be pulled, no machine with room), or "".
func RunnerFailure(ctx context.Context, client kubernetes.Interface, runnerName string) string {
	pods, err := client.CoreV1().Pods(RunnerNamespace).List(ctx, metav1.ListOptions{LabelSelector: RunnerNameLabel + "=" + runnerName})
	if err != nil || len(pods.Items) == 0 {
		return ""
	}
	pod := pods.Items[0]
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "ContainerCreating" {
			return w.Reason + ": " + w.Message
		}
		if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
			return fmt.Sprintf("exited %d: %s %s", t.ExitCode, t.Reason, t.Message)
		}
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Message != "" {
			return c.Message
		}
	}
	return ""
}

// RunnerNodes is the machines a pool with none chosen runs on: those that
// build (the builder label), ready, schedulable, and with no taint that keeps
// a runner off beyond the builds-only one. Machines that only join the network
// are not cluster nodes at all.
func RunnerNodes(ctx context.Context, client kubernetes.Interface) ([]string, error) {
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range nodes.Items {
		if n.Spec.Unschedulable || n.Labels[BuilderNodeLabel] != BuilderNodeValue {
			continue
		}
		ready, kept := false, false
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				ready = true
			}
		}
		for _, t := range n.Spec.Taints {
			if t.Key == meshRoleLabelKey && t.Value == meshRoleBuilderValue {
				continue
			}
			if t.Effect == corev1.TaintEffectNoSchedule || t.Effect == corev1.TaintEffectNoExecute {
				kept = true
			}
		}
		if ready && !kept {
			out = append(out, n.Name)
		}
	}
	return out, nil
}

// PrePullRunnerImage pulls image onto node ahead of any job, with a Job that
// only starts and exits, so a runner there starts in seconds. A pull already
// under way, or done within the Job's lifetime, is not asked for again.
func PrePullRunnerImage(ctx context.Context, client kubernetes.Interface, node, image string) error {
	if image == "" {
		image = DefaultRunnerImage
	}
	sum := sha256.Sum256([]byte(node + "\x00" + image))
	name := "runner-pull-" + hex.EncodeToString(sum[:6])
	if err := EnsureNamespace(ctx, client, RunnerNamespace); err != nil {
		return err
	}
	if _, err := client.BatchV1().Jobs(RunnerNamespace).Get(ctx, name, metav1.GetOptions{}); err == nil {
		return nil
	}
	backoff := int32(0)
	ttl := int32(int((pullEvery - 5*time.Minute) / time.Second))
	deadline := int64(30 * 60)
	labels := map[string]string{"app": runnerPullApp, "managed-by": "meshploy"}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: RunnerNamespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					NodeName:                     node,
					Tolerations:                  []corev1.Toleration{builderToleration()},
					AutomountServiceAccountToken: boolPtr(false),
					EnableServiceLinks:           boolPtr(false),
					ActiveDeadlineSeconds:        &deadline,
					Containers: []corev1.Container{{
						Name:            "pull",
						Image:           image,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Command:         []string{"/bin/true"},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
						},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: boolPtr(false),
							RunAsNonRoot:             boolPtr(true),
							RunAsUser:                int64Ptr(1001),
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
					}},
				},
			},
		},
	}
	_, err := client.BatchV1().Jobs(RunnerNamespace).Create(ctx, job, metav1.CreateOptions{})
	if k8serrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// pullEvery is how often runner images are pulled again, so a machine whose
// image cleanup removed one gets it back.
const pullEvery = time.Hour

// PullEvery is pullEvery, for the controller's schedule.
func PullEvery() time.Duration { return pullEvery }

// PoolPlacement counts a pool's runner pods per machine, of those placed and
// not finished.
func PoolPlacement(ctx context.Context, client kubernetes.Interface, poolID string) (map[string]int, error) {
	pods, err := client.CoreV1().Pods(RunnerNamespace).List(ctx, metav1.ListOptions{LabelSelector: RunnerPoolLabel + "=" + poolID})
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, p := range pods.Items {
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		out[p.Spec.NodeName]++
	}
	return out, nil
}

// builderToleration lets a runner onto a builds-only machine, whose taint
// keeps apps off it but not build work.
func builderToleration() corev1.Toleration {
	return corev1.Toleration{Key: meshRoleLabelKey, Operator: corev1.TolerationOpEqual, Value: meshRoleBuilderValue, Effect: corev1.TaintEffectNoSchedule}
}

// Fits counts, per machine, how many runners of size could run there at once:
// what the machine has free, plus what the pool's own runners there already
// hold, since those make room when they finish. Free is the machine's
// allocatable less what every other running pod has asked for.
func Fits(ctx context.Context, client kubernetes.Interface, nodes []string, poolID string, size RunnerSize) (map[string]int, error) {
	if size.CPUMilli == 0 {
		size = SizeOf("")
	}
	out := map[string]int{}
	for _, name := range nodes {
		node, err := client.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			continue
		}
		cpu := node.Status.Allocatable.Cpu().MilliValue()
		mem := node.Status.Allocatable.Memory().Value()
		pods, err := client.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: "spec.nodeName=" + name})
		if err != nil {
			return nil, err
		}
		for _, pod := range pods.Items {
			if pod.Spec.NodeName != name || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
				continue
			}
			if pod.Labels[RunnerPoolLabel] == poolID {
				continue // the pool's own runners: their room is the pool's
			}
			for _, c := range pod.Spec.Containers {
				cpu -= c.Resources.Requests.Cpu().MilliValue()
				mem -= c.Resources.Requests.Memory().Value()
			}
		}
		n := cpu / size.CPUMilli
		if m := mem / (size.MemoryMiB << 20); m < n {
			n = m
		}
		if n < 0 {
			n = 0
		}
		out[name] = int(n)
	}
	return out, nil
}
