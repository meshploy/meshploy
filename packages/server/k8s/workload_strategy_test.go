package k8s

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// A workload with a volume is replaced rather than rolled: a rolling update
// starts the new pod first, and with one replica Kubernetes keeps the old pod
// until the new one is ready, so anything holding a single-writer file on that
// volume deadlocks. A workload without one keeps the rolling update.
func TestDeploymentStrategyFollowsVolumes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params WorkloadParams
		want   appsv1.DeploymentStrategyType
	}{
		{
			name:   "with a volume",
			params: WorkloadParams{Name: "keycloak", Namespace: "proj", Image: "keycloak:26.0", VolumeMounts: []VolumeAttachment{{PVCName: "vol-1ef649", MountPath: "/opt/keycloak/data"}}},
			want:   appsv1.RecreateDeploymentStrategyType,
		},
		{
			name:   "a model run as an API",
			params: WorkloadParams{Name: "qwen", Namespace: "proj", Image: "llama", Restricted: true, VolumeMounts: []VolumeAttachment{{PVCName: "model-1", MountPath: "/models/qwen", ReadOnly: true}}},
			want:   appsv1.RecreateDeploymentStrategyType,
		},
		{
			name:   "without one",
			params: WorkloadParams{Name: "web", Namespace: "proj", Image: "nginx"},
			want:   appsv1.RollingUpdateDeploymentStrategyType,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			if err := ApplyDeployment(t.Context(), client, tc.params); err != nil {
				t.Fatalf("apply: %v", err)
			}
			got, err := client.AppsV1().Deployments(tc.params.Namespace).Get(t.Context(), tc.params.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if got.Spec.Strategy.Type != tc.want {
				t.Errorf("strategy is %q, want %q", got.Spec.Strategy.Type, tc.want)
			}
		})
	}
}

// No pod gets Kubernetes' legacy service-link variables. A namespace with a
// service called neo4j otherwise gives every container NEO4J_PORT_7687_TCP_PORT
// and a dozen more, and Neo4j reads its own NEO4J_* variables as configuration:
// it refused to start until these were switched off.
func TestPodsDoNotGetServiceLinkVariables(t *testing.T) {
	client := fake.NewSimpleClientset()
	if err := ApplyDeployment(t.Context(), client, WorkloadParams{Name: "neo4j", Namespace: "docai", Image: "neo4j"}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got, err := client.AppsV1().Deployments("docai").Get(t.Context(), "neo4j", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	links := got.Spec.Template.Spec.EnableServiceLinks
	if links == nil || *links {
		t.Errorf("service links are %v, want them off", links)
	}
}

// Two database servers on one volume corrupt it, so a changed database is
// replaced, one applied before the strategy was set included.
func TestDatabaseIsReplacedNotRolled(t *testing.T) {
	client := fake.NewSimpleClientset(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "shop"},
		Spec: appsv1.DeploymentSpec{Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType}}})
	for _, name := range []string{"db", "new"} {
		if err := ApplyDatabaseDeployment(t.Context(), client, DatabaseWorkloadParams{Name: name, Namespace: "shop", Image: "postgres:17", Port: 5432}); err != nil {
			t.Fatal(err)
		}
		d, err := client.AppsV1().Deployments("shop").Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if d.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || d.Spec.Strategy.RollingUpdate != nil {
			t.Errorf("%s: strategy %+v, want Recreate", name, d.Spec.Strategy)
		}
	}
}
