package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

// Workspace features: what an organization uses only when an owner or admin
// has turned it on, so the console of one that does not never shows it.
//
// A feature in use is on: it cannot be turned off while something uses it, and
// nothing that would use it is made while it is off. So a switch never stops
// anything that runs.

// WorkspaceFeature names a feature in the API.
type WorkspaceFeature string

const (
	FeatureRunners  WorkspaceFeature = "runners"
	FeaturePreviews WorkspaceFeature = "previews"
)

// workspaceFeatures is every feature, as the console lists them, with its
// column on db.Organization.
var workspaceFeatures = []struct {
	key    WorkspaceFeature
	column string
	on     func(db.Organization) bool
}{
	{FeatureRunners, "runners_enabled", func(o db.Organization) bool { return o.RunnersEnabled }},
	{FeaturePreviews, "previews_enabled", func(o db.Organization) bool { return o.PreviewsEnabled }},
}

var (
	ErrFeatureUnknown = errors.New("no such feature")
	// ErrFeatureOff refuses to make something that uses a feature which is off.
	ErrFeatureOff = errors.New("an owner or admin turns them on under Features first")
	// ErrFeatureInUse refuses to turn off a feature something uses.
	ErrFeatureInUse = errors.New("still in use")
)

// WorkspaceFeatureView is a feature, whether it is on, and what uses it.
type WorkspaceFeatureView struct {
	Key     WorkspaceFeature       `json:"key" enum:"runners,previews"`
	Enabled bool                   `json:"enabled"`
	UsedBy  []WorkspaceFeatureUser `json:"used_by" doc:"The runner pools, or the projects with previews on. While there are any, the feature cannot be turned off"`
}

// WorkspaceFeatureUser is a runner pool or a project that uses a feature.
type WorkspaceFeatureUser struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type FeatureService struct{ db *gorm.DB }

// List returns every feature of an organization.
func (s *FeatureService) List(ctx context.Context, orgID uuid.UUID) ([]WorkspaceFeatureView, error) {
	var org db.Organization
	if err := s.db.WithContext(ctx).First(&org, "id = ?", orgID).Error; err != nil {
		return nil, err
	}
	out := make([]WorkspaceFeatureView, 0, len(workspaceFeatures))
	for _, f := range workspaceFeatures {
		used, err := featureUsers(ctx, s.db, orgID, f.key)
		if err != nil {
			return nil, err
		}
		out = append(out, WorkspaceFeatureView{Key: f.key, Enabled: f.on(org), UsedBy: used})
	}
	return out, nil
}

// Set turns a feature on, or off when nothing uses it.
func (s *FeatureService) Set(ctx context.Context, orgID uuid.UUID, key WorkspaceFeature, on bool) error {
	for _, f := range workspaceFeatures {
		if f.key != key {
			continue
		}
		if !on {
			used, err := featureUsers(ctx, s.db, orgID, key)
			if err != nil {
				return err
			}
			if len(used) > 0 {
				return featureInUse(key, len(used))
			}
		}
		res := s.db.WithContext(ctx).Model(&db.Organization{}).Where("id = ?", orgID).Update(f.column, on)
		if res.Error == nil && res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return res.Error
	}
	return ErrFeatureUnknown
}

// Require refuses with ErrFeatureOff when a feature is off.
func (s *FeatureService) Require(ctx context.Context, orgID uuid.UUID, key WorkspaceFeature) error {
	return requireFeature(ctx, s.db, orgID, key)
}

func requireFeature(ctx context.Context, gdb *gorm.DB, orgID uuid.UUID, key WorkspaceFeature) error {
	var org db.Organization
	if err := gdb.WithContext(ctx).First(&org, "id = ?", orgID).Error; err != nil {
		return err
	}
	for _, f := range workspaceFeatures {
		if f.key == key && f.on(org) {
			return nil
		}
	}
	what := "CI runners are off in this workspace"
	if key == FeaturePreviews {
		what = "pull request previews are off in this workspace"
	}
	return fmt.Errorf("%s: %w", what, ErrFeatureOff)
}

func featureInUse(key WorkspaceFeature, n int) error {
	one, many, first := "runner pool", "runner pools", "remove"
	if key == FeaturePreviews {
		one, many, first = "project previews its pull requests", "projects preview their pull requests", "turn previews off for"
	}
	if n == 1 {
		return fmt.Errorf("%w: 1 %s. First %s it", ErrFeatureInUse, one, first)
	}
	return fmt.Errorf("%w: %d %s. First %s them", ErrFeatureInUse, n, many, first)
}

func featureUsers(ctx context.Context, gdb *gorm.DB, orgID uuid.UUID, key WorkspaceFeature) ([]WorkspaceFeatureUser, error) {
	out := []WorkspaceFeatureUser{}
	q := gdb.WithContext(ctx)
	switch key {
	case FeatureRunners:
		q = q.Model(&db.RunnerPool{}).Select("id, name").Where("organization_id = ?", orgID)
	case FeaturePreviews:
		q = q.Model(&db.Project{}).Select("id, name").Where("organization_id = ?", orgID).
			Where("id IN (?)", gdb.Model(&db.PreviewSettings{}).Select("project_id"))
	default:
		return nil, ErrFeatureUnknown
	}
	return out, q.Order("name").Scan(&out).Error
}
