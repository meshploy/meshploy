package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
)

// What a preview copies of a service, and how the copy follows the original.
//
// A copy is made once and brought up to date with a push, when what it was
// made from has changed since (db.PreviewCopy.Definition). So a change someone
// made in the preview itself stays until the original changes too.

// copyForPreview copies a service with the config files and volumes it runs
// with. A volume starts empty: what is in the original's is never read.
func copyForPreview(ctx context.Context, tx *gorm.DB, src db.Service, level uuid.UUID) (*db.Service, error) {
	dst, err := copyService(ctx, tx, src, level)
	if err != nil {
		return nil, err
	}
	if err := copyFiles(ctx, tx, src.ID, dst); err != nil {
		return nil, err
	}
	return dst, copyVolumes(ctx, tx, src.ID, dst)
}

// updateCopy brings a copy in line with the service it was made from. Its
// name, its image and what it has recorded of itself stay.
func updateCopy(ctx context.Context, tx *gorm.DB, src db.Service, dst *db.Service) error {
	tx = tx.WithContext(ctx)
	def := serviceCopy(src, dst.ProjectID)
	if err := tx.Model(&db.Service{}).Where("id = ?", dst.ID).Select(copiedServiceFields).Updates(&def).Error; err != nil {
		return err
	}
	if src.BuildConfig != nil {
		build := buildConfigCopy(*src.BuildConfig, dst.ID)
		if err := tx.Model(&db.BuildConfig{}).Where("service_id = ?", dst.ID).Select(copiedBuildFields).Updates(&build).Error; err != nil {
			return err
		}
	}

	// A port that stays keeps its row, which knows the node port it was given.
	var ports []db.ServicePort
	if err := tx.Where("service_id = ?", dst.ID).Find(&ports).Error; err != nil {
		return err
	}
	kept := map[uuid.UUID]bool{}
	for _, want := range src.Ports {
		at := slices.IndexFunc(ports, func(p db.ServicePort) bool { return p.Port == want.Port && !kept[p.ID] })
		if at < 0 {
			port := portCopy(want, dst.ID)
			if err := tx.Create(&port).Error; err != nil {
				return err
			}
			continue
		}
		kept[ports[at].ID] = true
		if err := tx.Model(&db.ServicePort{}).Where("id = ?", ports[at].ID).Updates(map[string]any{
			"name": want.Name, "is_http": want.IsHTTP, "is_primary": want.IsPrimary, "is_public": want.IsPublic,
		}).Error; err != nil {
			return err
		}
	}
	for _, p := range ports {
		if !kept[p.ID] {
			if err := tx.Delete(&db.ServicePort{}, "id = ?", p.ID).Error; err != nil {
				return err
			}
		}
	}

	if err := tx.Where("service_id = ?", dst.ID).Delete(&db.ServiceVariableGroup{}).Error; err != nil {
		return err
	}
	if err := copyAttachedGroups(ctx, tx, src.ID, dst.ID); err != nil {
		return err
	}
	if err := copyAttachedModels(ctx, tx, src.ID, dst); err != nil {
		return err
	}
	// Routes made since; one that is there already keeps its name and is left.
	var level db.Project
	if err := tx.First(&level, "id = ?", dst.ProjectID).Error; err != nil {
		return err
	}
	if err := copyRoutes(ctx, tx, src.ID, dst, level); err != nil {
		return err
	}
	if err := copyFiles(ctx, tx, src.ID, dst); err != nil {
		return err
	}
	return copyVolumes(ctx, tx, src.ID, dst)
}

// copyFiles gives dst copies of the config files src mounts, in place of the
// ones it has. Two services that share a file share its copy.
func copyFiles(ctx context.Context, tx *gorm.DB, src uuid.UUID, dst *db.Service) error {
	tx = tx.WithContext(ctx)
	attached := func(service uuid.UUID) (files []db.ConfigFile, err error) {
		err = tx.Where("id IN (?)", tx.Model(&db.ServiceConfigFile{}).Select("config_file_id").Where("service_id = ?", service)).
			Order("path").Find(&files).Error
		return files, err
	}
	old, err := attached(dst.ID)
	if err != nil {
		return err
	}
	if len(old) > 0 {
		if err := tx.Where("service_id = ?", dst.ID).Delete(&db.ServiceConfigFile{}).Error; err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(old))
		for i, f := range old {
			ids[i] = f.ID
		}
		if err := tx.Where("id IN ? AND id NOT IN (?)", ids, tx.Model(&db.ServiceConfigFile{}).Select("config_file_id")).
			Delete(&db.ConfigFile{}).Error; err != nil {
			return err
		}
	}
	files, err := attached(src)
	if err != nil || len(files) == 0 {
		return err
	}
	var here []db.ConfigFile
	if err := tx.Where("project_id = ?", dst.ProjectID).Find(&here).Error; err != nil {
		return err
	}
	for _, f := range files {
		at := slices.IndexFunc(here, func(h db.ConfigFile) bool {
			return h.Name == f.Name && h.Path == f.Path && h.Content == f.Content
		})
		if at < 0 {
			made := db.ConfigFile{ProjectID: dst.ProjectID, Name: f.Name, Path: f.Path, Content: f.Content}
			if err := tx.Create(&made).Error; err != nil {
				return err
			}
			here, at = append(here, made), len(here)
		}
		if err := tx.Create(&db.ServiceConfigFile{ServiceID: dst.ID, ConfigFileID: here[at].ID}).Error; err != nil {
			return err
		}
	}
	return nil
}

// copyVolumes gives dst an empty volume wherever src mounts one. A path that
// has one already keeps it, with what the preview wrote there, and a volume
// no longer mounted stays until the preview goes.
func copyVolumes(ctx context.Context, tx *gorm.DB, src uuid.UUID, dst *db.Service) error {
	tx = tx.WithContext(ctx)
	var want, have []db.VolumeMount
	if err := tx.Preload("Volume").Where("service_id = ?", src).Order("mount_path").Find(&want).Error; err != nil {
		return err
	}
	if err := tx.Where("service_id = ?", dst.ID).Find(&have).Error; err != nil {
		return err
	}
	for _, m := range want {
		if at := slices.IndexFunc(have, func(h db.VolumeMount) bool { return h.MountPath == m.MountPath }); at >= 0 {
			have = slices.Delete(have, at, at+1)
			continue
		}
		if err := checkProjectQuota(ctx, tx, dst.ProjectID, QuotaVolume, m.Volume.StorageGB); err != nil {
			return err
		}
		v := db.Volume{ProjectID: dst.ProjectID, Name: m.Volume.Name, Slug: volumeSlug(), StorageGB: m.Volume.StorageGB, Status: db.VolumeIdle}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		if err := tx.Create(&db.VolumeMount{VolumeID: v.ID, ServiceID: dst.ID, MountPath: m.MountPath}).Error; err != nil {
			return err
		}
	}
	for _, m := range have {
		if err := tx.Delete(&db.VolumeMount{}, "id = ?", m.ID).Error; err != nil {
			return err
		}
	}
	return nil
}

// definitionOf is a hash of everything a copy takes from src, the same for as
// long as a new copy would come out the same.
func definitionOf(ctx context.Context, tx *gorm.DB, src db.Service) (string, error) {
	tx = tx.WithContext(ctx)
	h := sha256.New()
	add := func(parts ...any) error {
		b, err := json.Marshal(parts)
		if err == nil {
			h.Write(append(b, '\n'))
		}
		return err
	}
	def := serviceCopy(src, uuid.Nil)
	def.Name, def.Slug, def.Image = "", "", ""            // not brought up to date
	if err := add(def, string(def.EnvVars)); err != nil { // which its JSON leaves out
		return "", err
	}
	if src.BuildConfig != nil {
		build := buildConfigCopy(*src.BuildConfig, uuid.Nil)
		build.Branch, build.AutoDeploy = "", false // the preview's own
		if err := add(build, string(build.BuildEnvVars)); err != nil {
			return "", err
		}
	}
	ports := make([]string, len(src.Ports))
	for i, p := range src.Ports {
		ports[i] = fmt.Sprintf("%05d %s %t %t %t", p.Port, p.Name, p.IsHTTP, p.IsPrimary, p.IsPublic)
	}
	slices.Sort(ports)

	var groups []uuid.UUID
	if err := tx.Model(&db.ServiceVariableGroup{}).Where("service_id = ?", src.ID).Order("group_id").Pluck("group_id", &groups).Error; err != nil {
		return "", err
	}
	var files []db.ConfigFile
	if err := tx.Where("id IN (?)", tx.Model(&db.ServiceConfigFile{}).Select("config_file_id").Where("service_id = ?", src.ID)).
		Order("path, name, id").Find(&files).Error; err != nil {
		return "", err
	}
	for _, f := range files {
		if err := add("file", f.Name, f.Path, string(f.Content)); err != nil {
			return "", err
		}
	}
	var mounts []string
	if err := tx.Model(&db.VolumeMount{}).Where("service_id = ?", src.ID).Order("mount_path").Pluck("mount_path", &mounts).Error; err != nil {
		return "", err
	}
	var routes []string
	if err := tx.Model(&db.Route{}).Joins("JOIN route_targets t ON t.route_id = routes.id").
		Where("t.service_id = ?", src.ID).Distinct().Order("routes.hostname").Pluck("routes.hostname", &routes).Error; err != nil {
		return "", err
	}
	if err := add(ports, groups, mounts, routes); err != nil {
		return "", err
	}
	// Added only where there are any, so what a service without models hashes
	// to does not depend on there being models at all.
	var models []db.ServiceModel
	if err := tx.Preload("Model").Where("service_id = ?", src.ID).Order("mount_path").Find(&models).Error; err != nil {
		return "", err
	}
	for _, m := range models {
		if err := add("model", m.ModelID, m.MountPath, m.Model.SpecHash); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// linkCopies leads the level's routes that were copied with one service, their
// other targets still on the originals, to those that have a copy here, by
// their original. Nothing here builds on push: Sync does, at the commit it read.
func linkCopies(tx *gorm.DB, level uuid.UUID, copies map[uuid.UUID]uuid.UUID) error {
	for from, to := range copies {
		// A route already serving waits for the copy's first deploy, which
		// gives it the address to send to.
		if err := tx.Model(&db.Route{}).
			Where("project_id = ? AND published AND id IN (?)", level, tx.Model(&db.RouteTarget{}).Select("route_id").Where("service_id = ?", from)).
			Updates(map[string]any{"published": false, "awaiting_deploy": true}).Error; err != nil {
			return err
		}
		if err := tx.Model(&db.RouteTarget{}).
			Where("service_id = ? AND route_id IN (?)", from, tx.Model(&db.Route{}).Select("id").Where("project_id = ?", level)).
			Updates(map[string]any{"service_id": to, "target_ip": "", "target_port": 0}).Error; err != nil {
			return err
		}
	}
	return tx.Model(&db.BuildConfig{}).
		Where("service_id IN (?)", tx.Model(&db.Service{}).Select("id").Where("project_id = ?", level)).
		Update("auto_deploy", false).Error
}

// refresh brings a preview's copies in line with the services they were made
// from: one whose original changed takes the change, a new service gets a
// copy, and one that is gone, or built from elsewhere now, is deleted. A copy
// someone deleted here is not made again.
func (s *PreviewService) refresh(ctx context.Context, p *db.Preview, services []db.Service) error {
	var rows []db.Service
	if err := s.db.WithContext(ctx).Where("project_id = ? AND type = ?", *p.LevelID, db.ServiceTypeApplication).Find(&rows).Error; err != nil {
		return err
	}
	here := map[uuid.UUID]*db.Service{}
	for i := range rows {
		here[lineageOf(rows[i])] = &rows[i]
	}
	next := map[string]db.PreviewCopy{}
	copies := map[uuid.UUID]uuid.UUID{}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		changed := false
		for _, sv := range services {
			lineage := lineageOf(sv)
			def, err := definitionOf(ctx, tx, sv)
			if err != nil {
				return err
			}
			dst, before := here[lineage], p.Copies[lineage.String()]
			switch {
			case dst == nil && before.Definition != "":
				next[lineage.String()] = before
				continue
			case dst == nil:
				if dst, err = copyForPreview(ctx, tx, sv, *p.LevelID); err != nil {
					return err
				}
				changed = true
			case def != before.Definition:
				if err := updateCopy(ctx, tx, sv, dst); err != nil {
					return err
				}
				before.Commit, changed = "", true
			}
			copies[sv.ID] = dst.ID
			next[lineage.String()] = db.PreviewCopy{Definition: def, Commit: before.Commit}
		}
		if !changed {
			return nil
		}
		return linkCopies(tx, *p.LevelID, copies)
	})
	if err != nil {
		return err
	}
	gone := p.Copies
	p.Copies = next
	for lineage := range gone {
		id, err := uuid.Parse(lineage)
		if _, stays := next[lineage]; stays || err != nil || here[id] == nil {
			continue
		}
		if err := s.deployments.cancelActive(ctx, here[id].ID, "Its service was deleted."); err != nil {
			return err
		}
		if _, err := s.promotions.RemoveFromLevel(ctx, here[id].ID); err != nil {
			return err
		}
	}
	return nil
}

// provisionVolumes claims the storage of a preview's volumes, which its
// services wait for.
func (s *PreviewService) provisionVolumes(ctx context.Context, level uuid.UUID) error {
	var volumes []db.Volume
	if err := s.db.WithContext(ctx).Preload("Project").Where("project_id = ?", level).Find(&volumes).Error; err != nil {
		return err
	}
	if len(volumes) == 0 || s.deployments.k8s == nil {
		return nil
	}
	namespace := volumes[0].Project.Slug
	if err := appk8s.EnsureNamespace(ctx, s.deployments.k8s, namespace); err != nil {
		return err
	}
	for _, v := range volumes {
		if err := appk8s.EnsureVolumePVC(ctx, s.deployments.k8s, v.Slug, namespace, v.StorageGB, ""); err != nil {
			return fmt.Errorf("volume %s: %w", v.Name, err)
		}
	}
	return nil
}

// untouched reports whether a push has nothing for a service: the files that
// changed since the commit it last built are none it watches, and that build
// did not fail. What cannot be told is built.
func (s *PreviewService) untouched(ctx context.Context, src *source, p *db.Preview, sv db.Service, watch db.StringArray, changed map[string][]string) bool {
	from := p.Copies[lineageOf(sv).String()].Commit
	if len(watch) == 0 || from == "" {
		return false
	}
	var last []db.Deployment
	if err := s.db.WithContext(ctx).Select("status", "source_commit").Where("service_id = ?", sv.ID).
		Order("created_at DESC").Limit(1).Find(&last).Error; err != nil || len(last) == 0 {
		return false
	}
	switch last[0].Status {
	case db.DeploymentSuccess, db.DeploymentRunning, db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying:
	default:
		return false
	}
	// Something else was deployed here since, by hand.
	if last[0].SourceCommit == "" || !strings.HasPrefix(from, last[0].SourceCommit) {
		return false
	}
	files, asked := changed[from]
	if !asked {
		files = s.changedFiles(ctx, &src.integration, p.Repo, from, p.Commit)
		changed[from] = files
	}
	return !pushTouches(watch, files)
}
