package k8s

import (
	"context"
	"sort"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestARunnerRunsOneJobWithOnlyItsConfig(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewSimpleClientset()
	p := RunnerParams{Name: "ci-ab12cd", PoolID: "pool-1", JITConfig: "ZW5jb2RlZA==", RuntimeClass: SandboxRuntimeClass}
	if err := StartRunner(ctx, cs, p); err != nil {
		t.Fatal(err)
	}
	ns, err := cs.CoreV1().Namespaces().Get(ctx, RunnerNamespace, metav1.GetOptions{})
	if err != nil || ns.Labels["managed-by"] != "meshploy" {
		t.Fatalf("namespace = %+v, %v; a cluster agent only writes in namespaces Meshploy labelled", ns, err)
	}
	job, err := cs.BatchV1().Jobs(RunnerNamespace).Get(ctx, "ci-ab12cd", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if *job.Spec.BackoffLimit != 0 || job.Spec.TTLSecondsAfterFinished == nil {
		t.Fatal("a runner is never retried, and its Job is reaped")
	}
	pod := job.Spec.Template.Spec
	c := pod.Containers[0]
	if c.Image != DefaultRunnerImage || pod.RuntimeClassName == nil || *pod.RuntimeClassName != SandboxRuntimeClass {
		t.Fatalf("image %s, runtime %v", c.Image, pod.RuntimeClassName)
	}
	if *pod.AutomountServiceAccountToken || *pod.EnableServiceLinks {
		t.Fatal("a runner gets no service account token and no service links")
	}
	if len(c.Env) != 1 || c.Env[0].Value != "ZW5jb2RlZA==" || c.Args[1] != "$("+runnerJITEnv+")" {
		t.Fatalf("env %+v args %v: the config is the runner's only input", c.Env, c.Args)
	}
	if len(pod.Tolerations) != 1 || pod.Tolerations[0].Key != "meshploy.com/role" || pod.Tolerations[0].Value != "builder" {
		t.Fatalf("tolerations %+v: a runner may go to a builds-only machine", pod.Tolerations)
	}
	if pod.NodeSelector["meshploy.com/role"] != "builder" || pod.Affinity != nil {
		t.Fatalf("selector %v affinity %v: with no machines chosen, a runner goes to a machine that builds", pod.NodeSelector, pod.Affinity)
	}
	sc := c.SecurityContext
	if *sc.AllowPrivilegeEscalation || !*sc.RunAsNonRoot || *sc.RunAsUser != 1001 {
		t.Fatal("a runner is not privileged and not root")
	}
	if job.Labels[RunnerPoolLabel] != "pool-1" || job.Spec.Template.Labels[RunnerNameLabel] != "ci-ab12cd" {
		t.Fatalf("labels %v", job.Labels)
	}

	jobs, err := PoolRunners(ctx, cs, "pool-1")
	if err != nil || len(jobs) != 1 {
		t.Fatalf("pool runners = %d, %v", len(jobs), err)
	}
	if other, _ := PoolRunners(ctx, cs, "pool-2"); len(other) != 0 {
		t.Fatal("another pool's runners are not this pool's")
	}
}

func TestARunnerWithoutAConfigIsRefused(t *testing.T) {
	if err := StartRunner(context.Background(), fake.NewSimpleClientset(), RunnerParams{Name: "x", PoolID: "p"}); err == nil {
		t.Fatal("a runner with no config was started")
	}
}

func TestByDefaultRunnersGoToTheMachinesThatBuild(t *testing.T) {
	ctx := context.Background()
	ready := []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	cs := fake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "apps-only"}, Status: corev1.NodeStatus{Conditions: ready}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{"meshploy.com/role": "builder"}}, Status: corev1.NodeStatus{Conditions: ready}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "builds-only", Labels: map[string]string{"meshploy.com/role": "builder"}}, Status: corev1.NodeStatus{Conditions: ready},
			Spec: corev1.NodeSpec{Taints: []corev1.Taint{{Key: "meshploy.com/role", Value: "builder", Effect: corev1.TaintEffectNoSchedule}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "down", Labels: map[string]string{"meshploy.com/role": "builder"}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cordoned", Labels: map[string]string{"meshploy.com/role": "builder"}}, Status: corev1.NodeStatus{Conditions: ready}, Spec: corev1.NodeSpec{Unschedulable: true}},
	)
	nodes, err := RunnerNodes(ctx, cs)
	sort.Strings(nodes)
	if err != nil || len(nodes) != 2 || nodes[0] != "builds-only" || nodes[1] != "worker" {
		t.Fatalf("nodes = %v, %v: by default runners go to every machine that builds, and only those", nodes, err)
	}

	if err := PrePullRunnerImage(ctx, cs, "worker", ""); err != nil {
		t.Fatal(err)
	}
	if err := PrePullRunnerImage(ctx, cs, "worker", ""); err != nil {
		t.Fatal(err)
	}
	jobs, _ := cs.BatchV1().Jobs(RunnerNamespace).List(ctx, metav1.ListOptions{})
	if len(jobs.Items) != 1 {
		t.Fatalf("pull jobs = %d: a pull under way is not asked for again", len(jobs.Items))
	}
	pod := jobs.Items[0].Spec.Template.Spec
	if pod.NodeName != "worker" || pod.Containers[0].Image != DefaultRunnerImage || pod.Containers[0].Command[0] != "/bin/true" {
		t.Fatalf("pull pod %+v", pod)
	}
	if jobs.Items[0].Labels[RunnerPoolLabel] != "" {
		t.Fatal("a pull is no pool's runner, so it is never counted as one")
	}
}

func TestAMachineFitsRunnersByWhatItHasFree(t *testing.T) {
	ctx := context.Background()
	alloc := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("8"), corev1.ResourceMemory: resource.MustParse("16Gi")}
	app := func(name, node, cpu, mem string, labels map[string]string, phase corev1.PodPhase) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", Labels: labels},
			Spec: corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "c", Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem)}}}}},
			Status: corev1.PodStatus{Phase: phase},
		}
	}
	cs := fake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{Allocatable: alloc}},
		app("web", "worker", "2", "4Gi", nil, corev1.PodRunning),
		app("done", "worker", "4", "8Gi", nil, corev1.PodSucceeded),
		app("own", "worker", "2", "4Gi", map[string]string{RunnerPoolLabel: "pool-1"}, corev1.PodRunning),
	)
	fits, err := Fits(ctx, cs, []string{"worker", "gone"}, "pool-1", SizeOf("standard"))
	if err != nil {
		t.Fatal(err)
	}
	// 8 cores and 16 GB, less the app's 2 and 4: 6 and 12 free, so three
	// standard runners, the pool's own runner included; a finished pod frees
	// its room, and a machine that does not exist fits nothing.
	if len(fits) != 1 || fits["worker"] != 3 {
		t.Fatalf("fits = %v", fits)
	}
	if large, _ := Fits(ctx, cs, []string{"worker"}, "pool-1", SizeOf("large")); large["worker"] != 1 {
		t.Fatalf("large fits = %v", large)
	}
	if SizeOf("huge").Name != "standard" {
		t.Fatal("an unknown size is standard")
	}
	r := runnerResources(SizeOf("small"))
	if r.Requests.Cpu().MilliValue() != 1000 || r.Limits.Cpu().MilliValue() != 2000 || r.Limits.Memory().Value() != 2<<30 {
		t.Fatalf("small = %+v: reserves 1 CPU and 2 GB, may burst to 2 CPU, memory capped", r)
	}
}
