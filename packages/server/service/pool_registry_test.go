package service_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	meshdb "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/service"
)

// A pool's build is sent to the guard rather than the registry, with a pass
// that opens its image and its folder; the deployment still names the image
// where a node pulls it.
func TestAPoolsBuildPushesThroughTheGuard(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "gw", Labels: map[string]string{"meshploy.com/role": "builder"}},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
	})
	service.UseK8sForTest(f.svcs, client)
	var reg meshdb.RegistryIntegration
	require.NoError(t, f.gdb.First(&reg, "organization_id = ?", f.project.OrganizationID).Error)
	service.UsePoolRegistryForTest(f.svcs, client, reg.Endpoint)
	host, _, _ := strings.Cut(reg.Endpoint, ":")

	src, err := f.svcs.Deployments.UploadSource(ctx, f.svc.ID, "my-app", bytes.NewReader(packFolder(t, file("index.js"))))
	require.NoError(t, err)
	dep, err := f.svcs.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: f.svc.ID, TriggeredBy: uuid.New()})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(dep.Image, reg.Endpoint+"/"), "a node pulls from the registry itself")

	env := waitForBuildEnv(t, client, f.project.Slug, dep.BuildJobName)
	image := strings.TrimPrefix(dep.Image, reg.Endpoint)
	assert.Equal(t, host+":4000", env["REGISTRY_HOST"])
	assert.Equal(t, host+":4000"+image, env["IMAGE_DEST"])
	assert.True(t, strings.HasPrefix(env["SOURCE_URL"], "http://"+host+":4000/v2/"))

	guard := httptest.NewServer(f.svcs.RegistryGuard)
	defer guard.Close()
	ask := func(method, path string) int {
		req, _ := http.NewRequest(method, guard.URL+path, nil)
		req.SetBasicAuth(env["REGISTRY_USER"], env["REGISTRY_PASS"])
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		return resp.StatusCode
	}
	repo := strings.Split(strings.TrimPrefix(image, "/"), ":")[0]
	assert.Equal(t, http.StatusOK, ask("GET", "/v2/"+f.buildConfig(t).UploadRepo+"/blobs/"+src.Digest), "its folder")
	assert.NotEqual(t, http.StatusForbidden, ask("POST", "/v2/"+repo+"/blobs/uploads/"), "its image")
	assert.Equal(t, http.StatusForbidden, ask("GET", "/v2/"+repo+"/tags/list"))
	assert.Equal(t, http.StatusForbidden, ask("POST", "/v2/other/blobs/uploads/"))
}

// A project runs its own images from the built-in registry, at any of its
// levels, and nobody else's, however the address is written. Images from
// anywhere else are its own business.
func TestAPoolsProjectRunsOnlyItsOwnImages(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	const registry = "100.64.0.1:5000"
	service.UsePoolRegistryForTest(f.svcs, client, registry)

	project := func(slug string, parent *uuid.UUID) meshdb.Project {
		p := meshdb.Project{OrganizationID: f.project.OrganizationID, Name: slug, Slug: slug + "-" + uuid.NewString()[:8], ParentProjectID: parent}
		require.NoError(t, f.gdb.Create(&p).Error)
		return p
	}
	deployed := func(p meshdb.Project, image, source string, status meshdb.DeploymentStatus) {
		s := meshdb.Service{ProjectID: p.ID, Name: "web", Slug: "web-" + uuid.NewString()[:8], Type: meshdb.ServiceTypeApplication, Image: image}
		require.NoError(t, f.gdb.Create(&s).Error)
		require.NoError(t, f.gdb.Create(&meshdb.Deployment{ServiceID: s.ID, Image: image, Source: source, Status: status}).Error)
	}
	shop := project("shop", nil)
	staging := project("shop-staging", &shop.ID)
	bank := project("bank", nil)
	built := registry + "/shop-staging-web:abc12345"
	deployed(staging, built, meshdb.DeploySourceBuild, meshdb.DeploymentBuilding)
	kept := registry + "/shop-gone-web:abc12345"
	deployed(shop, kept, meshdb.DeploySourcePromotion, meshdb.DeploymentSuccess)
	// Naming another project's image leaves a deployment behind too, which
	// must not count as having built it.
	deployed(bank, built, meshdb.DeploySourceImage, meshdb.DeploymentFailed)

	run := func(p meshdb.Project, image string) error {
		return appk8s.ApplyDeployment(ctx, client, appk8s.WorkloadParams{Name: "web", Namespace: p.Slug, Image: image})
	}
	assert.NoError(t, run(staging, built), "where it was built")
	assert.NoError(t, run(shop, built), "promoted to the level above")
	assert.NoError(t, run(shop, kept), "promoted from a level since removed")
	for _, image := range []string{"nginx", "nginx:1.29", "ghcr.io/acme/app:1", "registry.example.com:5000/app"} {
		assert.NoError(t, run(bank, image), image)
	}
	for _, image := range []string{
		built, kept, strings.Replace(built, "100.64.0.1", "127.0.0.1", 1), strings.Replace(built, "100.64.0.1", "localhost", 1),
		strings.Replace(built, "100.64.0.1", "[::ffff:100.64.0.1]", 1), strings.Replace(built, "5000", "4000", 1), " " + built,
	} {
		assert.ErrorIs(t, run(bank, image), service.ErrNotYourImage, image)
	}
	assert.ErrorIs(t, run(shop, registry+"/shop-web:never"), service.ErrNotYourImage, "an image nobody built")
	assert.ErrorIs(t, run(meshdb.Project{Slug: "kube-system"}, built), service.ErrNotYourImage, "no project at all")

	err := appk8s.ApplyCronJob(ctx, client, appk8s.CronJobParams{Name: "tick", Namespace: bank.Slug, Schedule: "* * * * *", Image: built})
	assert.ErrorIs(t, err, service.ErrNotYourImage, "a scheduled job")
	err = appk8s.CreateRunJob(ctx, client, appk8s.RunJobParams{JobName: "once", Namespace: bank.Slug, Image: built})
	assert.ErrorIs(t, err, service.ErrNotYourImage, "a job run by hand")
	err = appk8s.RunOnce(ctx, client, appk8s.WorkloadParams{Name: "once", Namespace: bank.Slug, Image: built}, 0)
	assert.ErrorIs(t, err, service.ErrNotYourImage, "a service that runs once")
	err = appk8s.ApplyDatabaseDeployment(ctx, client, appk8s.DatabaseWorkloadParams{Name: "db", Namespace: bank.Slug, Image: built})
	assert.ErrorIs(t, err, service.ErrNotYourImage, "a database")
}
