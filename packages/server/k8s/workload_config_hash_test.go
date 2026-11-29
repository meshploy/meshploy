package k8s

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// A config file reaches a running pod only through new pods, so an edited file
// changes the pod template and rolls the Deployment; re-applying the same
// files changes nothing.
func TestEditedConfigFileRollsTheDeployment(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	p := WorkloadParams{Name: "web", Namespace: "app", Image: "nginx:1.27",
		ConfigFiles: []ConfigFileMount{{Path: "/etc/app/settings.php", Content: "a"}}}
	hash := func() string {
		t.Helper()
		if err := ApplyDeployment(ctx, client, p); err != nil {
			t.Fatal(err)
		}
		d, err := client.AppsV1().Deployments("app").Get(ctx, "web", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return d.Spec.Template.Annotations[ConfigHashAnnotation]
	}

	first := hash()
	if first == "" {
		t.Fatal("the pod template has no hash of its config files")
	}
	if again := hash(); again != first {
		t.Errorf("the same files changed the template: %s then %s", first, again)
	}
	p.ConfigFiles[0].Content = "b"
	if edited := hash(); edited == first {
		t.Error("an edited file left the pod template as it was, so nothing would roll")
	}
	p.ConfigFiles[0] = ConfigFileMount{Path: "/etc/app/other.php", Content: "b"}
	if moved := hash(); moved == first {
		t.Error("a file moved to another path left the template as it was")
	}
	p.ConfigFiles = nil
	if none := hash(); none != "" {
		t.Errorf("a workload with no config files carries a hash: %q", none)
	}
}
