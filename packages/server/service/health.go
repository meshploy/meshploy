package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
)

// Why a service is not staying up, read from its pods.
//
// A pod that keeps dying still says "Running" most of the time: Kubernetes
// restarts it, and the reason lives in the container's last termination. So
// the console asks for this summary rather than trusting the status alone:
// an out-of-memory kill, a process that keeps exiting, an image that cannot
// be pulled, a container that cannot start. It describes now: an exit counts
// only while the container has not stayed up since, so a service that
// restarted while its database came up, and runs, shows nothing.

// Trouble kinds, most specific first.
const (
	TroubleImagePull   = "image_pull"    // the image cannot be pulled
	TroubleCannotStart = "cannot_start"  // the container cannot be created: a missing secret, a bad command
	TroubleOutOfMemory = "out_of_memory" // killed for going over its memory limit
	TroubleCrashing    = "crashing"      // keeps exiting and being restarted
	// TroubleCPU is a crash because the image needs a CPU feature the
	// machine lacks: nothing in the app fixes it, the machine or the image
	// version does.
	TroubleCPU = "cpu_unsupported"
)

const troubleWindow = 30 * time.Minute

// steadyAfter is how long a container stays up after an exit before that exit
// stops counting. A process that keeps exiting is waiting between its
// restarts (CrashLoopBackOff), not running, so it still reads as crashing.
const steadyAfter = 2 * time.Minute

// Trouble is what is wrong with a service's pods, when something is.
type Trouble struct {
	Kind        string     `json:"kind"`
	Restarts    int32      `json:"restarts"`
	LastAt      *time.Time `json:"last_at,omitempty"`
	ExitCode    int32      `json:"exit_code,omitempty"`
	Message     string     `json:"message,omitempty"`
	MemoryLimit string     `json:"memory_limit,omitempty"`
}

// troubleOf reads one service's pods as of now; nil when they are fine.
func troubleOf(pods []appk8s.PodInfo, now time.Time) *Trouble {
	var t Trouble
	var oom, recentExit, crashLoop bool
	var imagePull, cannotStart string
	for _, p := range pods {
		t.Restarts += p.Restarts
		if p.MemoryLimit != "" {
			t.MemoryLimit = p.MemoryLimit
		}
		switch p.WaitingReason {
		case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
			imagePull = p.WaitingMessage
		case "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			cannotStart = p.WaitingMessage
		case "CrashLoopBackOff":
			crashLoop = true
		}
		steady := p.RunningSince != nil && now.Sub(*p.RunningSince) >= steadyAfter
		if p.LastFinishedAt != nil && now.Sub(*p.LastFinishedAt) < troubleWindow && !steady {
			if t.LastAt == nil || p.LastFinishedAt.After(*t.LastAt) {
				t.LastAt, t.ExitCode = p.LastFinishedAt, p.LastExitCode
			}
			if p.LastReason == "OOMKilled" {
				oom = true
			} else if p.Restarts > 0 {
				recentExit = true
			}
		}
	}
	switch {
	case imagePull != "":
		t.Kind, t.Message = TroubleImagePull, imagePull
	case cannotStart != "":
		t.Kind, t.Message = TroubleCannotStart, cannotStart
	case oom:
		t.Kind = TroubleOutOfMemory
	case crashLoop || recentExit:
		t.Kind = TroubleCrashing
	default:
		return nil
	}
	return &t
}

// podsStuck is pods waiting on something Kubernetes keeps retrying with a
// back-off: a process that keeps exiting, an image that cannot be pulled, a
// container that cannot be created. A pod still pulling or starting is not
// stuck, nor is one whose first pull failed (ErrImagePull, which a network
// blip also gives).
func podsStuck(pods []appk8s.PodInfo) bool {
	for _, p := range pods {
		switch p.WaitingReason {
		case "CrashLoopBackOff", "ImagePullBackOff", "InvalidImageName",
			"CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			return true
		}
	}
	return false
}

// Troubles is every service in a project (or level) that is not staying up,
// by service id: one call to the cluster for the whole project.
func (s *WorkloadService) Troubles(ctx context.Context, projectID uuid.UUID) (map[uuid.UUID]*Trouble, error) {
	out := map[uuid.UUID]*Trouble{}
	if s.k8s == nil {
		return out, nil
	}
	var project db.Project
	if err := s.db.WithContext(ctx).Select("id", "slug").First(&project, "id = ?", projectID).Error; err != nil {
		return nil, err
	}
	var services []db.Service
	if err := s.db.WithContext(ctx).Preload("DatabaseConfig").Where("project_id = ?", projectID).Find(&services).Error; err != nil {
		return nil, err
	}
	if len(services) == 0 {
		return out, nil
	}
	pods, err := appk8s.ListManagedPods(ctx, s.k8s, project.Slug)
	if err != nil {
		return out, nil // no namespace yet: nothing running, nothing wrong
	}
	byApp := map[string][]appk8s.PodInfo{}
	for _, p := range pods {
		byApp[p.App] = append(byApp[p.App], p)
	}
	now := time.Now()
	for i := range services {
		// A run-once service's exits are its runs finishing; its deploy says
		// whether they worked.
		if services[i].RunOnce {
			continue
		}
		pods := byApp[s.k8sName(ctx, &services[i])]
		if t := troubleOf(pods, now); t != nil {
			if t.Kind == TroubleCrashing {
				s.explainCPU(ctx, project.Slug, pods, t)
			}
			out[services[i].ID] = t
		}
	}
	return out, nil
}

// cpuSeen remembers, per pod and restart, which CPU feature its last stop
// needed ("" for none): a pod that crash-loops for days is read once per
// restart, not on every page that shows its health.
var cpuSeen = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

// explainCPU turns a crash into TroubleCPU when the container's last lines
// say its image needs a CPU feature the machine lacks.
func (s *WorkloadService) explainCPU(ctx context.Context, namespace string, pods []appk8s.PodInfo, t *Trouble) {
	for _, p := range pods {
		if p.Restarts == 0 || p.LastExitCode == 0 {
			continue
		}
		key := fmt.Sprintf("%s/%s/%d", namespace, p.Name, p.Restarts)
		cpuSeen.Lock()
		feature, ok := cpuSeen.m[key]
		cpuSeen.Unlock()
		if !ok {
			feature = appk8s.MissingCPUFeature(p.LastExitCode, appk8s.LastOutput(ctx, s.k8s, namespace, p.Name, true, 20))
			cpuSeen.Lock()
			if len(cpuSeen.m) > 1000 {
				cpuSeen.m = map[string]string{}
			}
			cpuSeen.m[key] = feature
			cpuSeen.Unlock()
		}
		if feature != "" {
			t.Kind, t.Message = TroubleCPU, appk8s.CPUFeatureMessage(feature, p.NodeName)
			return
		}
	}
}
