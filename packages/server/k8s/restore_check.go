package k8s

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

// A restore check restores a backup into a scratch copy of its database: a
// pod of the same image in a namespace of its own, with nothing in front of
// it and storage that goes with the pod. Kept apart from the projects, it
// takes none of their quota, and nothing of theirs can reach it.

// RestoreCheckNamespace holds the scratch copies.
const RestoreCheckNamespace = "meshploy-restore-checks"

// restoreCheckApp labels every scratch copy, so one left behind is found.
const restoreCheckApp = "meshploy-restore-check"

// ScratchContainer is the scratch copy's one container.
const ScratchContainer = "db"

// ScratchDatabase is a scratch copy to start.
type ScratchDatabase struct {
	Name     string
	Image    string
	Env      []corev1.EnvVar
	Args     []string
	DataPath string
	// DiskLimit bounds what the copy may write, so a backup far larger than
	// expected fails its check instead of filling a node's disk.
	DiskLimit int64
}

// CreateScratchDatabase starts a scratch copy. Its container is told its pod's
// address as POD_IP: a database image's first start runs a temporary server
// reachable only from inside, so answering there means the real one is up.
func CreateScratchDatabase(ctx context.Context, client kubernetes.Interface, p ScratchDatabase) error {
	if err := EnsureNamespace(ctx, client, RestoreCheckNamespace); err != nil {
		return fmt.Errorf("namespace: %w", err)
	}
	limit := resource.NewQuantity(p.DiskLimit, resource.BinarySI)
	deadline := int64(2 * 60 * 60)
	env := append([]corev1.EnvVar{{
		Name:      "POD_IP",
		ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.podIP"}},
	}}, p.Env...)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      p.Name,
			Namespace: RestoreCheckNamespace,
			Labels:    map[string]string{"app": restoreCheckApp, "managed-by": "meshploy"},
		},
		Spec: corev1.PodSpec{
			EnableServiceLinks:           boolPtr(false),
			AutomountServiceAccountToken: boolPtr(false),
			// A pod left behind by an API that stopped mid-check ends itself.
			ActiveDeadlineSeconds: &deadline,
			// Redis is restored by restarting its server: the container comes
			// back and loads the snapshot from the same storage.
			RestartPolicy: corev1.RestartPolicyAlways,
			Containers: []corev1.Container{{
				Name:            ScratchContainer,
				Image:           p.Image,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Env:             env,
				Args:            p.Args,
				VolumeMounts:    []corev1.VolumeMount{{Name: "data", MountPath: p.DataPath}},
				Resources:       ScratchResources(*limit),
			}},
			Volumes: []corev1.Volume{{
				Name:         "data",
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: limit}},
			}},
		},
	}
	_, err := client.CoreV1().Pods(RestoreCheckNamespace).Create(ctx, pod, metav1.CreateOptions{})
	return err
}

// A scratch copy's CPU and memory. Its small requests are what it gets when
// the node is busy: the kernel shares CPU by request, so the node's apps keep
// theirs and the restore slows down. The limits bound it when the node is
// idle, so a restore never takes more than one core.
const (
	ScratchCPURequest    = "100m"
	ScratchCPULimit      = "1"
	ScratchMemoryRequest = "256Mi"
	ScratchMemoryLimit   = "2Gi"
)

// ScratchResources is a scratch copy's requests and limits, its disk among
// them.
func ScratchResources(disk resource.Quantity) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(ScratchCPURequest),
			corev1.ResourceMemory: resource.MustParse(ScratchMemoryRequest),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse(ScratchCPULimit),
			corev1.ResourceMemory:           resource.MustParse(ScratchMemoryLimit),
			corev1.ResourceEphemeralStorage: disk,
		},
	}
}

// AwaitScratchDatabase waits for a scratch copy's container to run, and says
// why it does not: no node had room, or its image could not be pulled.
func AwaitScratchDatabase(ctx context.Context, client kubernetes.Interface, name string, within time.Duration) error {
	deadline := time.Now().Add(within)
	why := "it did not start"
	for time.Now().Before(deadline) {
		pod, err := client.CoreV1().Pods(RestoreCheckNamespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if pod.Status.Phase == corev1.PodRunning {
			for _, cs := range pod.Status.ContainerStatuses {
				if cs.Name == ScratchContainer && cs.State.Running != nil {
					return nil
				}
			}
		}
		if pod.Status.Phase == corev1.PodFailed {
			return fmt.Errorf("the scratch copy stopped: %s", strings.TrimSpace(pod.Status.Reason+" "+pod.Status.Message))
		}
		for _, c := range pod.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Message != "" {
				why = "no machine could take it: " + c.Message
			}
		}
		for _, cs := range pod.Status.ContainerStatuses {
			if w := cs.State.Waiting; w != nil && (w.Reason == "ErrImagePull" || w.Reason == "ImagePullBackOff") {
				return fmt.Errorf("its image could not be pulled: %s", w.Message)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("the scratch copy did not start within %s: %s", within, why)
}

// ScratchEvicted says whether a scratch copy was stopped for writing more
// than its limit, and how much that was.
func ScratchEvicted(ctx context.Context, client kubernetes.Interface, name string) (bool, string) {
	pod, err := client.CoreV1().Pods(RestoreCheckNamespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return false, ""
	}
	return pod.Status.Reason == "Evicted", pod.Status.Message
}

// ScratchOutOfMemory says whether a scratch copy's database was stopped for
// using more than its memory limit.
func ScratchOutOfMemory(ctx context.Context, client kubernetes.Interface, name string) bool {
	pod, err := client.CoreV1().Pods(RestoreCheckNamespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return false
	}
	for _, c := range pod.Status.ContainerStatuses {
		for _, t := range []*corev1.ContainerStateTerminated{c.State.Terminated, c.LastTerminationState.Terminated} {
			if t != nil && t.Reason == "OOMKilled" {
				return true
			}
		}
	}
	return false
}

// DeleteScratchDatabase removes a scratch copy and its storage.
func DeleteScratchDatabase(ctx context.Context, client kubernetes.Interface, name string) error {
	grace := int64(0)
	err := client.CoreV1().Pods(RestoreCheckNamespace).Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: &grace})
	if err != nil && !k8serrors.IsNotFound(err) {
		return err
	}
	return nil
}

// SweepScratchDatabases removes scratch copies older than a check can take:
// ones an API left behind when it stopped mid-check.
func SweepScratchDatabases(ctx context.Context, client kubernetes.Interface, olderThan time.Duration) {
	pods, err := client.CoreV1().Pods(RestoreCheckNamespace).List(ctx, metav1.ListOptions{LabelSelector: "app=" + restoreCheckApp})
	if err != nil {
		return
	}
	for _, p := range pods.Items {
		if time.Since(p.CreationTimestamp.Time) > olderThan {
			_ = DeleteScratchDatabase(ctx, client, p.Name)
		}
	}
}

// ExecOutput runs cmd in a pod's container, with stdin when it is not nil,
// and returns what it wrote. A command that exits non-zero is an error that
// carries its stderr.
func ExecOutput(
	ctx context.Context,
	client kubernetes.Interface,
	restCfg *rest.Config,
	namespace, podName, containerName string,
	cmd []string,
	stdin io.Reader,
) (stdout, stderr string, err error) {
	req := client.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(podName).
		Namespace(namespace).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: containerName,
			Command:   cmd,
			Stdin:     stdin != nil,
			Stdout:    true,
			Stderr:    true,
			TTY:       false,
		}, scheme.ParameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(restCfg, "POST", req.URL())
	if err != nil {
		return "", "", fmt.Errorf("create executor: %w", err)
	}
	out, errOut := &capped{max: 64 << 10}, &capped{max: 64 << 10}
	opts := remotecommand.StreamOptions{Stdout: out, Stderr: errOut}
	if stdin != nil {
		opts.Stdin = stdin
	}
	if err := exec.StreamWithContext(ctx, opts); err != nil {
		return out.String(), errOut.String(), fmt.Errorf("%w; stderr=%s", err, errOut.String())
	}
	return out.String(), errOut.String(), nil
}

// capped keeps the start of what is written to it, up to max bytes, and
// drops the rest: a restore can print a line per statement.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}
