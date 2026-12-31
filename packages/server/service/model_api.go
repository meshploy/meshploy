package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The apps models run as (model_serve.go), once they are there: which ones,
// asking one something, and changing its key.

const (
	modelKeyVar  = "LLAMA_API_KEY"  // what the server reads
	callerKeyVar = "OPENAI_API_KEY" // what its callers read
)

// RunningModelAPI is an app a model runs as.
type RunningModelAPI struct {
	ModelID   uuid.UUID
	ServiceID uuid.UUID
	Name      string
	LevelID   uuid.UUID
	Status    db.ServiceStatus
	URL       string
	GroupID   *uuid.UUID
	GroupName string
}

// APIs is the apps each of models runs as, in any level.
func (s *ModelService) APIs(ctx context.Context, models []uuid.UUID) ([]RunningModelAPI, error) {
	if len(models) == 0 {
		return nil, nil
	}
	var rows []db.ModelAPI
	if err := s.db.WithContext(ctx).Preload("Service.Project").Preload("Group").Where("model_id IN ?", models).Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]RunningModelAPI, len(rows))
	for i, r := range rows {
		out[i] = RunningModelAPI{
			ModelID: *r.ModelID, ServiceID: r.ServiceID, Name: r.Service.Name, LevelID: r.Service.ProjectID, Status: r.Service.Status,
			URL: modelURL(workloadName(ctx, s.db, &r.Service), r.Service.Project.Slug), GroupID: r.GroupID,
		}
		if r.Group != nil {
			out[i].GroupName = r.Group.Name
		}
	}
	return out, nil
}

// modelAPI is a service that runs a model as an API.
func modelAPI(ctx context.Context, tx *gorm.DB, serviceID uuid.UUID) (*db.ModelAPI, error) {
	var api db.ModelAPI
	err := tx.WithContext(ctx).Preload("Service.Project").First(&api, "service_id = ?", serviceID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, huma.Error404NotFound("this service does not run a model as an API")
	}
	return &api, err
}

// ModelAnswer is what a running model said to one message.
type ModelAnswer struct {
	Text      string  `json:"text"`
	Tokens    int     `json:"tokens" doc:"How long the answer is, in tokens"`
	PerSecond float64 `json:"per_second" doc:"Tokens written a second"`
	Cut       bool    `json:"cut" doc:"It was longer than a try may be, and stops here"`
}

const (
	tryTokens  = 300
	tryTimeout = 90 * time.Second
)

// askScript asks the server from inside its own container, so no address or
// network rule is in the way and the key never leaves it.
var askScript = fmt.Sprintf(`exec curl -sS --max-time %d -H "Authorization: Bearer $%s" -H "Content-Type: application/json" --data-binary @- "http://127.0.0.1:${LLAMA_ARG_PORT:-%d}/v1/chat/completions"`,
	int(tryTimeout/time.Second), modelKeyVar, llamaServerPort)

// Ask sends a running model one message, for trying it out.
func (s *ModelService) Ask(ctx context.Context, serviceID uuid.UUID, message string) (*ModelAnswer, error) {
	if message = strings.TrimSpace(message); message == "" {
		return nil, huma.Error400BadRequest("write a message to send")
	}
	api, err := modelAPI(ctx, s.db, serviceID)
	if err != nil {
		return nil, err
	}
	if s.k8s == nil {
		return nil, errNoModelCluster
	}
	if api.Service.Status != db.ServiceRunning {
		return nil, huma.Error409Conflict(api.Service.Name + " is not running yet")
	}
	body, err := json.Marshal(map[string]any{
		"messages":   []map[string]string{{"role": "user", "content": message}},
		"max_tokens": tryTokens,
		// Models that think first would spend a short answer on it. Others
		// ignore this.
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	})
	if err != nil {
		return nil, err
	}
	said, err := s.askApp(ctx, api.Service.Project.Slug, workloadName(ctx, s.db, &api.Service), body)
	if err != nil {
		log.Printf("models: ask %s: %v", api.Service.Name, err)
		return nil, huma.Error502BadGateway("the model did not answer. It may be busy, or slower than the minute and a half a try waits: its logs say more")
	}
	var reply struct {
		Choices []struct {
			Message      struct{ Content string } `json:"message"`
			FinishReason string                   `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			Tokens int `json:"completion_tokens"`
		} `json:"usage"`
		Timings struct {
			PerSecond float64 `json:"predicted_per_second"`
		} `json:"timings"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(said), &reply); err != nil || len(reply.Choices) == 0 {
		why := reply.Error.Message
		if why == "" {
			why = "its answer could not be read"
		}
		return nil, huma.Error502BadGateway("the model answered with an error: " + why)
	}
	c := reply.Choices[0]
	return &ModelAnswer{Text: strings.TrimSpace(c.Message.Content), Tokens: reply.Usage.Tokens, PerSecond: reply.Timings.PerSecond, Cut: c.FinishReason == "length"}, nil
}

func (s *ModelService) askApp(ctx context.Context, namespace, app string, body []byte) (string, error) {
	if s.ask != nil {
		return s.ask(ctx, namespace, app, body)
	}
	ctx, cancel := context.WithTimeout(ctx, tryTimeout+10*time.Second)
	defer cancel()
	pod, err := appk8s.FindRunningPod(ctx, s.k8s, namespace, app)
	if err != nil {
		return "", err
	}
	out, _, err := appk8s.ExecOutput(ctx, s.k8s, s.deployments.cluster.RestConfig(), namespace, pod, app, []string{"sh", "-c", askScript}, strings.NewReader(string(body)))
	return out, err
}

// ModelCaller is an app or a job given a model's key through its variable
// group.
type ModelCaller struct {
	ID    uuid.UUID `json:"-"`
	Kind  string    `json:"kind" enum:"service,job"`
	Name  string    `json:"name"`
	Level string    `json:"level" doc:"The environment level it is in; production for a project's own"`
	// Restarted is false for one in another level, which the right to change
	// this one does not reach, and for a job, which takes it at its next run.
	Restarted bool `json:"restarted" doc:"Whether a change of the key starts it again by itself"`
}

// callers is who the variable group of api is attached to.
func (s *ModelService) callers(ctx context.Context, tx *gorm.DB, api *db.ModelAPI) ([]ModelCaller, error) {
	out := []ModelCaller{}
	if api.GroupID == nil {
		return out, nil
	}
	tx = tx.WithContext(ctx)
	var services []db.Service
	if err := tx.Preload("Project").Where("id IN (?)", tx.Model(&db.ServiceVariableGroup{}).Select("service_id").Where("group_id = ?", *api.GroupID)).
		Order("name").Find(&services).Error; err != nil {
		return nil, err
	}
	for _, c := range services {
		running := c.Status == db.ServiceRunning && !c.RunOnce
		out = append(out, ModelCaller{ID: c.ID, Kind: "service", Name: c.Name, Level: levelName(c.Project), Restarted: running && c.ProjectID == api.Service.ProjectID})
	}
	var jobs []db.Job
	if err := tx.Preload("Project").Where("id IN (?)", tx.Model(&db.JobVariableGroup{}).Select("job_id").Where("group_id = ?", *api.GroupID)).
		Order("name").Find(&jobs).Error; err != nil {
		return nil, err
	}
	for _, j := range jobs {
		out = append(out, ModelCaller{ID: j.ID, Kind: "job", Name: j.Name, Level: levelName(j.Project)})
	}
	return out, nil
}

// Callers is who calls the model a service runs, as far as its variable group
// says.
func (s *ModelService) Callers(ctx context.Context, serviceID uuid.UUID) ([]ModelCaller, error) {
	api, err := modelAPI(ctx, s.db, serviceID)
	if err != nil {
		return nil, err
	}
	return s.callers(ctx, s.db, api)
}

// ChangeKey gives a running model a new key, in the app and in the variable
// group its callers read, and starts the app again. The old key stops working
// once the new version answers; the callers are started again then
// (tellCallers).
func (s *ModelService) ChangeKey(ctx context.Context, serviceID uuid.UUID) (*db.Deployment, []ModelCaller, error) {
	key, err := newModelKey()
	if err != nil {
		return nil, nil, err
	}
	var callers []ModelCaller
	var stopped bool
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The app's row is the lock: two changes at once would leave the app
		// with one key and its callers with the other.
		var svc db.Service
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&svc, "id = ?", serviceID).Error; err != nil {
			return huma.Error404NotFound("service not found")
		}
		api, err := modelAPI(ctx, tx, serviceID)
		if err != nil {
			return err
		}
		if err := checkProjectHold(ctx, tx, svc.ProjectID); err != nil {
			return err
		}
		var busy int64
		if err := tx.Model(&db.Deployment{}).Where("service_id = ? AND status IN ?", serviceID,
			[]db.DeploymentStatus{db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying}).Count(&busy).Error; err != nil {
			return err
		}
		if busy > 0 {
			return huma.Error409Conflict(svc.Name + " is being deployed: change its key once that has finished")
		}
		stopped = svc.Status == db.ServiceStopped
		if callers, err = s.callers(ctx, tx, api); err != nil {
			return err
		}
		if err := tx.Model(&db.Service{}).Where("id = ?", serviceID).Update("env_vars", db.EncryptedString(setEnvLine(string(svc.EnvVars), modelKeyVar, key))).Error; err != nil {
			return err
		}
		if api.GroupID != nil {
			item := db.VariableGroupItem{GroupID: *api.GroupID, Key: callerKeyVar}
			if err := tx.Where(&item).Assign(db.VariableGroupItem{Value: db.EncryptedString(key), IsSecret: true}).FirstOrCreate(&item).Error; err != nil {
				return err
			}
		}
		return tx.Model(&db.ModelAPI{}).Where("id = ?", api.ID).Update("key_changed_at", time.Now()).Error
	})
	if err != nil || stopped {
		return nil, callers, err
	}
	d, err := s.deployments.Redeploy(ctx, serviceID)
	if errors.Is(err, ErrNothingToRedeploy) {
		return nil, callers, nil // it never ran, so nobody has the old key
	}
	return d, callers, err
}

// setEnvLine sets one variable in a block of KEY=VALUE lines.
func setEnvLine(block, key, value string) string {
	lines, set := strings.Split(block, "\n"), false
	kept := lines[:0]
	for _, l := range lines {
		if name, _, ok := strings.Cut(l, "="); ok && strings.TrimSpace(name) == key {
			if set {
				continue
			}
			l, set = key+"="+value, true
		}
		kept = append(kept, l)
	}
	if !set {
		kept = append(kept, key+"="+value)
	}
	return strings.TrimPrefix(strings.Join(kept, "\n"), "\n")
}

// tellCallers starts again the apps that call a model whose key changed, once
// the model answers with the new one. It goes by what is saved, so an API that
// restarted meanwhile still does it.
func (s *ModelService) tellCallers(ctx context.Context) {
	var changed []db.ModelAPI
	if err := s.db.WithContext(ctx).Preload("Service").Where("key_changed_at IS NOT NULL").Find(&changed).Error; err != nil {
		log.Printf("models: %v", err)
		return
	}
	for i := range changed {
		api := &changed[i]
		// One that is stopped answers nobody meanwhile, so nothing waits for it.
		var done int64
		if err := s.db.WithContext(ctx).Model(&db.Deployment{}).
			Where("service_id = ? AND status = ? AND created_at >= ?", api.ServiceID, db.DeploymentSuccess, *api.KeyChangedAt).Count(&done).Error; err != nil || done == 0 && api.Service.Status != db.ServiceStopped {
			continue
		}
		callers, err := s.callers(ctx, s.db, api)
		if err != nil {
			log.Printf("models: who calls %s: %v", api.Service.Name, err)
			continue
		}
		// Taken off first, and only if no newer change came: starting an app
		// again twice is worse than a person having to do it.
		res := s.db.WithContext(ctx).Model(&db.ModelAPI{}).Where("id = ? AND key_changed_at = ?", api.ID, *api.KeyChangedAt).Update("key_changed_at", nil)
		if res.Error != nil || res.RowsAffected == 0 {
			continue
		}
		for _, c := range callers {
			if !c.Restarted {
				continue
			}
			_, err := s.deployments.Redeploy(ctx, c.ID)
			if errors.Is(err, ErrNothingToRedeploy) {
				err = s.deployments.ReapplyService(ctx, c.ID)
			}
			if err != nil {
				log.Printf("models: start %s again with the new key of %s: %v", c.Name, api.Service.Name, err)
			}
		}
	}
}

// forgetModelAPI takes away the variable group made for an app that ran a
// model, as the app goes. What people added to the group stays theirs.
func forgetModelAPI(tx *gorm.DB, serviceID uuid.UUID) error {
	var api db.ModelAPI
	if err := tx.First(&api, "service_id = ?", serviceID).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if api.GroupID == nil {
		return nil
	}
	if err := tx.Where("group_id = ? AND key IN ?", *api.GroupID, []string{"OPENAI_BASE_URL", callerKeyVar, "OPENAI_MODEL"}).Delete(&db.VariableGroupItem{}).Error; err != nil {
		return err
	}
	var left int64
	if err := tx.Model(&db.VariableGroupItem{}).Where("group_id = ?", *api.GroupID).Count(&left).Error; err != nil || left > 0 {
		return err
	}
	return tx.Where("id = ? AND system_managed = false", *api.GroupID).Delete(&db.VariableGroup{}).Error
}
