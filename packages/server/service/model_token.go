package service

import (
	"context"
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
)

// Saved Hugging Face tokens, for repositories that are private or whose terms
// an account has accepted. A token is only ever sent to Hugging Face: by the
// API to list a repository's files, and by the fetcher to download them. It
// is not sent to an address someone types, which could be their own.

// tokenScope is the organization and the project whose tokens a level may use.
func (s *ModelService) tokenScope(ctx context.Context, projectID uuid.UUID) (orgID, root uuid.UUID, err error) {
	if root, err = rootProject(ctx, s.db, projectID); err != nil {
		return
	}
	var p db.Project
	err = s.db.WithContext(ctx).Select("id", "organization_id").First(&p, "id = ?", root).Error
	return p.OrganizationID, root, err
}

// Tokens is those a project may use: its own, which all its levels share, and
// the organization's.
func (s *ModelService) Tokens(ctx context.Context, projectID uuid.UUID) ([]db.ModelCredential, error) {
	orgID, root, err := s.tokenScope(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := []db.ModelCredential{}
	err = s.db.WithContext(ctx).Where("organization_id = ? AND (project_id = ? OR project_id IS NULL)", orgID, root).Order("name").Find(&out).Error
	return out, err
}

// Token is one a project may use.
func (s *ModelService) Token(ctx context.Context, projectID, id uuid.UUID) (*db.ModelCredential, error) {
	all, err := s.Tokens(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, huma.Error404NotFound("token not found")
}

// AddToken saves a token Hugging Face accepts, for a project or for every
// project of its organization.
func (s *ModelService) AddToken(ctx context.Context, projectID uuid.UUID, name, token string, everyProject bool) (*db.ModelCredential, error) {
	name, token = strings.TrimSpace(name), strings.TrimSpace(token)
	if name == "" {
		return nil, huma.Error400BadRequest("give the token a name")
	}
	orgID, root, err := s.tokenScope(ctx, projectID)
	if err != nil {
		return nil, err
	}
	usable, err := s.Tokens(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, t := range usable {
		if t.Name == name {
			return nil, huma.Error409Conflict("there is already a token named " + name)
		}
	}
	account, err := s.hub.account(ctx, token)
	if err != nil {
		return nil, badRequest(err)
	}
	t := &db.ModelCredential{OrganizationID: orgID, ProjectID: &root, Name: name, Account: account, Token: db.EncryptedString(token)}
	if everyProject {
		t.ProjectID = nil
	}
	return t, s.db.WithContext(ctx).Create(t).Error
}

// ReplaceToken puts a new token in place of a saved one, for the models that
// use it.
func (s *ModelService) ReplaceToken(ctx context.Context, projectID, id uuid.UUID, token string) (*db.ModelCredential, error) {
	t, err := s.Token(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if t.Account, err = s.hub.account(ctx, token); err != nil {
		return nil, badRequest(err)
	}
	t.Token = db.EncryptedString(token)
	return t, s.db.WithContext(ctx).Model(t).Select("account", "token").Updates(t).Error
}

// DeleteToken removes a token no model needs.
func (s *ModelService) DeleteToken(ctx context.Context, projectID, id uuid.UUID) error {
	if _, err := s.Token(ctx, projectID, id); err != nil {
		return err
	}
	var models []db.Model
	if err := s.db.WithContext(ctx).Preload("Project").Where("credential_id = ?", id).Order("name").Find(&models).Error; err != nil {
		return err
	}
	if len(models) > 0 {
		// The organization's token may be used by projects the person cannot see.
		here, elsewhere := []string{}, 0
		_, root, err := s.tokenScope(ctx, projectID)
		if err != nil {
			return err
		}
		for _, m := range models {
			if m.ProjectID == root || (m.Project.ParentProjectID != nil && *m.Project.ParentProjectID == root) {
				here = append(here, m.Name)
			} else {
				elsewhere++
			}
		}
		if elsewhere > 0 {
			here = append(here, "models of other projects")
		}
		return huma.Error409Conflict("the token is still used by " + strings.Join(here, ", ") + ": replace it, or change them first")
	}
	return s.db.WithContext(ctx).Delete(&db.ModelCredential{}, "id = ?", id).Error
}

// tokenFor is the secret of the token a model is given, "" for none.
func (s *ModelService) tokenFor(ctx context.Context, projectID uuid.UUID, id *uuid.UUID) (string, error) {
	if id == nil {
		return "", nil
	}
	t, err := s.Token(ctx, projectID, *id)
	if err != nil {
		return "", err
	}
	if t.Token == "" {
		return "", errors.New("the saved token is empty")
	}
	return string(t.Token), nil
}
