package k8s

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// A download is one job with its secret: started once, read as it goes, and
// gone with everything it had.
func TestAModelDownloadFromStartToEnd(t *testing.T) {
	ctx := t.Context()
	client := fake.NewSimpleClientset()
	d := ModelDownload{Name: "model-ab-1", Namespace: "shop", ClaimName: "model-ab", NodeName: "worker", Spec: `{"files":[]}`}
	require.NoError(t, StartModelDownload(ctx, client, d))
	require.NoError(t, StartModelDownload(ctx, client, d), "another waiter may start the same one")

	job, err := client.BatchV1().Jobs("shop").Get(ctx, d.Name, metav1.GetOptions{})
	require.NoError(t, err)
	pod := job.Spec.Template.Spec
	require.Equal(t, DefaultFetcherImage(), pod.Containers[0].Image)
	require.Equal(t, "worker", pod.NodeName)
	require.Equal(t, "model-ab", pod.Volumes[0].PersistentVolumeClaim.ClaimName)
	// What is downloaded is told through a secret: it may carry a token.
	for _, e := range pod.Containers[0].Env {
		if e.Name == "FETCH_SPEC" || e.Name == "FETCH_TOKEN" {
			require.NotNil(t, e.ValueFrom.SecretKeyRef)
			require.Empty(t, e.Value)
		}
	}

	st, err := GetModelDownload(ctx, client, "shop", d.Name)
	require.NoError(t, err)
	require.True(t, st.Exists)
	require.False(t, st.Running || st.Succeeded || st.Failed)

	waiting := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "shop", Labels: map[string]string{"job-name": d.Name}, CreationTimestamp: metav1.NewTime(time.Now())},
		Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "no such image"}}}}}}
	_, err = client.CoreV1().Pods("shop").Create(ctx, waiting, metav1.CreateOptions{})
	require.NoError(t, err)
	st, err = GetModelDownload(ctx, client, "shop", d.Name)
	require.NoError(t, err)
	require.False(t, st.Running)
	require.Contains(t, st.Waiting, "ImagePullBackOff")

	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "DeadlineExceeded"}}
	_, err = client.BatchV1().Jobs("shop").UpdateStatus(ctx, job, metav1.UpdateOptions{})
	require.NoError(t, err)
	st, err = GetModelDownload(ctx, client, "shop", d.Name)
	require.NoError(t, err)
	require.True(t, st.Failed)
	require.NotEmpty(t, st.Reason)

	require.NoError(t, DeleteModelDownload(ctx, client, "shop", d.Name))
	require.NoError(t, DeleteModelDownload(ctx, client, "shop", d.Name))
	st, err = GetModelDownload(ctx, client, "shop", d.Name)
	require.NoError(t, err)
	require.False(t, st.Exists)
	secrets, err := client.CoreV1().Secrets("shop").List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, secrets.Items)
}

// A read-only claim is shared by the old pod and the new one, so it does not
// cost a service its rolling update. One it writes to does.
func TestAReadOnlyClaimKeepsTheRollingUpdate(t *testing.T) {
	model := VolumeAttachment{PVCName: "model-ab", MountPath: "/models/m", ReadOnly: true}
	data := VolumeAttachment{PVCName: "data", MountPath: "/data"}
	for want, mounts := range map[appsv1.DeploymentStrategyType][]VolumeAttachment{
		appsv1.RollingUpdateDeploymentStrategyType: {model},
		appsv1.RecreateDeploymentStrategyType:      {model, data},
	} {
		client := fake.NewSimpleClientset()
		require.NoError(t, ApplyDeployment(t.Context(), client, WorkloadParams{Name: "app", Namespace: "shop", Image: "app:1", Replicas: 1, VolumeMounts: mounts}))
		dep, err := client.AppsV1().Deployments("shop").Get(t.Context(), "app", metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, want, dep.Spec.Strategy.Type)
		require.True(t, dep.Spec.Template.Spec.Containers[0].VolumeMounts[0].ReadOnly)
	}
}
