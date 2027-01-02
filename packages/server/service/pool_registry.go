package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/registryguard"
	"gorm.io/gorm"
)

// The built-in registry in a pool (MESH_POOL). It keeps every project's images
// and asks nobody who they are, so there a project's own code is kept from it
// on both sides: its builds push through registryguard with a pass for the one
// image they make, and its apps run only images its project built.

// poolRegistry is the built-in registry as a pool's projects may use it. Nil
// outside a pool, where nothing changes.
type poolRegistry struct {
	db       *gorm.DB
	endpoint string // the registry's, host:port on the mesh
	push     string // where builds push: the API on the same host
	guard    *registryguard.Guard
}

// passSlack is how long a build's pass outlives the longest build: the time
// its pod may wait for a node.
const passSlack = 30 * time.Minute

func newPoolRegistry(gdb *gorm.DB, endpoint string, apiPort int, secret string) (*poolRegistry, error) {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil {
		return nil, fmt.Errorf("the built-in registry's address %q: %w", endpoint, err)
	}
	return &poolRegistry{
		db: gdb, endpoint: endpoint, push: net.JoinHostPort(host, fmt.Sprint(apiPort)),
		guard: registryguard.New(secret, &url.URL{Scheme: "http", Host: endpoint}),
	}, nil
}

// forBuild points a build that pushes to the built-in registry at the guard,
// with a pass for its image and the folder it is made from. A build that
// pushes to a registry of the project's own is left as it is.
func (r *poolRegistry) forBuild(p *appk8s.BuildJobParams, sourceRepo string) {
	if r == nil || strings.TrimSuffix(p.RegistryHost, "/") != r.endpoint {
		return
	}
	_, repo, tag := splitImageRef(p.ImageDest)
	pass := registryguard.Pass{Repo: repo, Tag: tag, Expires: time.Now().Add(appk8s.BuildDeadline + passSlack).Unix()}
	if p.Source != nil {
		pass.SourceRepo, pass.SourceDigest = sourceRepo, p.Source.Digest
		src := *p.Source
		src.URL = uploadBlobURL(r.push, sourceRepo, src.Digest)
		p.Source = &src
	}
	p.ImageDest = r.push + "/" + repo + ":" + tag
	p.RegistryHost, p.RegistryUser, p.RegistryPass = r.push, registryguard.User, r.guard.Issue(pass)
}

// ErrNotYourImage is an app or a job that names an image in the built-in
// registry its project did not build.
var ErrNotYourImage = errors.New("this image is in the built-in registry, and this project did not build it: a project can run only its own images from there")

// checkImage refuses an image in the built-in registry unless the project, or
// a level of it, built it. A deployment that succeeded counts as well as a
// build: an image promoted from a level that has since gone is still the
// project's. One deployed by naming it counts only once it has passed here.
func (r *poolRegistry) checkImage(ctx context.Context, namespace, image string) error {
	if !r.holds(image) {
		return nil
	}
	var p db.Project
	if err := r.db.WithContext(ctx).Select("id", "parent_project_id").First(&p, "slug = ?", namespace).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotYourImage
		}
		return fmt.Errorf("check whose image this is: %w", err)
	}
	root := p.ID
	if p.ParentProjectID != nil {
		root = *p.ParentProjectID
	}
	var n int64
	err := r.db.WithContext(ctx).Model(&db.Deployment{}).
		Joins("JOIN services ON services.id = deployments.service_id").
		Joins("JOIN projects ON projects.id = services.project_id").
		Where("projects.id = ? OR projects.parent_project_id = ?", root, root).
		Where("deployments.image = ?", image).
		Where("deployments.source = ? OR deployments.status = ?", db.DeploySourceBuild, db.DeploymentSuccess).
		Count(&n).Error
	if err != nil {
		return fmt.Errorf("check whose image this is: %w", err)
	}
	if n == 0 {
		return ErrNotYourImage
	}
	return nil
}

// holds says whether a node would look for image in the built-in registry: at
// its address, or at the gateway's loopback, where it answers too.
func (r *poolRegistry) holds(image string) bool {
	host, _, ok := strings.Cut(strings.TrimSpace(image), "/")
	if !ok {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ours, _, _ := net.SplitHostPort(r.endpoint)
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.Equal(net.ParseIP(ours))
	}
	return host == strings.ToLower(ours)
}
