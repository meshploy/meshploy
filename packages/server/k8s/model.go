package k8s

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/meshploy/packages/server/version"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const fetcherImageRepo = "ghcr.io/meshploy/fetcher"

// DefaultFetcherImage is the model fetcher of this API's release channel, as
// DefaultBuilderImage is the builder's.
func DefaultFetcherImage() string {
	if version.Channel == "edge" {
		return fetcherImageRepo + ":main"
	}
	return fetcherImageRepo + ":latest"
}

// ModelDownload is a job that downloads a model's files into a claim. It is an
// ordinary pod of the project's namespace with no rights of its own: the
// addresses are a user's, so it can reach no more than their apps can.
type ModelDownload struct {
	Name      string // of the job and its secret
	Namespace string
	Image     string
	ClaimName string
	NodeName  string
	// Spec is what to download, as the fetcher reads it. It is handed over in
	// a secret, since an address can carry a signature.
	Spec string
	// Token is sent to the source, and to no address it redirects to.
	Token string
}

// ModelDir is where the fetcher finds the claim.
const ModelDir = "/model"

const (
	fetcherContainer = "fetcher"
	fetcherUser      = int64(65532)
	// ModelDownloadDeadline bounds one download.
	ModelDownloadDeadline = 6 * time.Hour
)

// StartModelDownload creates the job, and does nothing when it is there.
func StartModelDownload(ctx context.Context, client kubernetes.Interface, p ModelDownload) error {
	labels := map[string]string{"managed-by": "meshploy", "job-type": "model"}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace, Labels: labels},
		StringData: map[string]string{"spec": p.Spec, "token": p.Token},
	}
	if _, err := client.CoreV1().Secrets(p.Namespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil && !k8serrors.IsAlreadyExists(err) {
		return fmt.Errorf("model download secret: %w", err)
	}

	fromSecret := func(name, key string) corev1.EnvVar {
		return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: p.Name}, Key: key,
		}}}
	}
	image := p.Image
	if image == "" {
		image = DefaultFetcherImage()
	}
	user, retries, ttl := fetcherUser, int32(3), int32(24*60*60)
	deadline := int64(ModelDownloadDeadline / time.Second)
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			// The fetcher tries again by itself, and exits 1 for what trying
			// again does not change. These retries are for its pod: a machine
			// that restarted, a pod that was evicted.
			BackoffLimit: &retries,
			PodFailurePolicy: &batchv1.PodFailurePolicy{Rules: []batchv1.PodFailurePolicyRule{{
				Action:      batchv1.PodFailurePolicyActionFailJob,
				OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{Operator: batchv1.PodFailurePolicyOnExitCodesOpIn, Values: []int32{1}},
			}}},
			ActiveDeadlineSeconds:   &deadline,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"job-name": p.Name, "managed-by": "meshploy"}},
				Spec: corev1.PodSpec{
					DNSConfig:                    appDNSConfig(),
					EnableServiceLinks:           boolPtr(false),
					AutomountServiceAccountToken: boolPtr(false),
					RestartPolicy:                corev1.RestartPolicyNever,
					NodeName:                     p.NodeName,
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: boolPtr(true), RunAsUser: &user, RunAsGroup: &user, FSGroup: &user,
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{{
						Name:            fetcherContainer,
						Image:           image,
						ImagePullPolicy: corev1.PullAlways,
						Env:             []corev1.EnvVar{fromSecret("FETCH_SPEC", "spec"), fromSecret("FETCH_TOKEN", "token")},
						VolumeMounts:    []corev1.VolumeMount{{Name: "model", MountPath: ModelDir}},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: boolPtr(false),
							ReadOnlyRootFilesystem:   boolPtr(true),
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("512Mi")},
						},
					}},
					Volumes: []corev1.Volume{{Name: "model", VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: p.ClaimName},
					}}},
				},
			},
		},
	}
	if _, err := client.BatchV1().Jobs(p.Namespace).Create(ctx, job, metav1.CreateOptions{}); err != nil && !k8serrors.IsAlreadyExists(err) {
		return fmt.Errorf("model download job: %w", err)
	}
	return nil
}

// ModelDownloadState is how a download's job stands.
type ModelDownloadState struct {
	Exists    bool
	Succeeded bool
	Failed    bool
	// Running is a download whose pod has started.
	Running bool
	Since   time.Time
	// Waiting is why its pod has not started, when the cluster says.
	Waiting string
	// Reason is why the job failed, when the cluster is what ended it.
	Reason string
}

// GetModelDownload reads a download's job.
func GetModelDownload(ctx context.Context, client kubernetes.Interface, namespace, name string) (ModelDownloadState, error) {
	job, err := client.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return ModelDownloadState{}, nil
	}
	if err != nil {
		return ModelDownloadState{}, err
	}
	st := ModelDownloadState{Exists: true, Succeeded: job.Status.Succeeded > 0, Since: job.CreationTimestamp.Time}
	st.Failed = !st.Succeeded && jobGaveUp(job)
	for _, c := range job.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Reason == batchv1.JobReasonDeadlineExceeded {
			st.Reason = "the download took longer than " + ModelDownloadDeadline.String()
		}
	}
	pod := jobPod(ctx, client, namespace, name)
	if pod == nil {
		st.Waiting = "the cluster has not made its pod"
		return st, nil
	}
	if pod.Status.Phase != corev1.PodPending {
		st.Running = true
	}
	if pod.Status.Message != "" {
		st.Waiting = pod.Status.Message
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil {
			st.Waiting = strings.TrimSpace(w.Reason + " " + w.Message)
		}
	}
	return st, nil
}

// ModelDownloadLog is the end of what a download's pod has said.
func ModelDownloadLog(ctx context.Context, client kubernetes.Interface, namespace, name string) string {
	pod := jobPod(ctx, client, namespace, name)
	if pod == nil {
		return ""
	}
	tail := int64(20)
	rc, err := client.CoreV1().Pods(namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: fetcherContainer, TailLines: &tail}).Stream(ctx)
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, _ := io.ReadAll(io.LimitReader(rc, 1<<20))
	return string(b)
}

// DeleteModelDownload removes a download's job, its pod and its secret.
func DeleteModelDownload(ctx context.Context, client kubernetes.Interface, namespace, name string) error {
	bg := metav1.DeletePropagationBackground
	if err := client.BatchV1().Jobs(namespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg}); err != nil && !k8serrors.IsNotFound(err) {
		return err
	}
	if err := client.CoreV1().Secrets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
		return err
	}
	return nil
}

// ClaimsInUse is the claims a namespace's pods mount.
func ClaimsInUse(ctx context.Context, client kubernetes.Interface, namespace string) (map[string]bool, error) {
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range pods.Items {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim != nil {
				out[v.PersistentVolumeClaim.ClaimName] = true
			}
		}
	}
	return out, nil
}
