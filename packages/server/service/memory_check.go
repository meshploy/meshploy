package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Whether there is memory for a service's next deploy, said before it starts
// rather than after it failed. It warns and never blocks: other pods come and
// go while a deploy runs.

// MemoryNote kinds.
const (
	MemoryNoRoom = "no_room" // no machine it may run on has its request left to give
	MemoryTight  = "tight"   // it may use more than the machine has free now
)

// MemoryNote is one thing to know about a service's memory before a deploy.
type MemoryNote struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// memoryFree is a machine the service may run on, with what it has left.
type memoryFree struct {
	name string
	room int64 // left to be requested
	free int64 // not in use now; -1 when no reading is recent
}

// recentSample is how old a reading of a machine may be to count as now.
const recentSample = 5 * time.Minute

// MemoryNotes is what to know before svc is deployed. on is the cluster node
// it was decided it goes to, empty when that is still open.
func (s *PlacementService) MemoryNotes(ctx context.Context, svc *db.Service, on string) ([]MemoryNote, error) {
	if s.k8s == nil || svc.Type != db.ServiceTypeApplication {
		return nil, nil
	}
	var project db.Project
	if err := s.db.WithContext(ctx).Select("id", "organization_id").First(&project, "id = ?", svc.ProjectID).Error; err != nil {
		return nil, err
	}
	p, err := s.Get(ctx, project.OrganizationID)
	if err != nil {
		return nil, err
	}
	// Mounting a volume stops the old version before the new one starts, as
	// running a model does, so what the old one holds is there for the new one.
	var volumes int64
	if err := s.db.WithContext(ctx).Model(&db.VolumeMount{}).Where("service_id = ?", svc.ID).Count(&volumes).Error; err != nil {
		return nil, err
	}

	var placed PlacedService
	if i := slices.IndexFunc(p.Services, func(ps PlacedService) bool { return ps.ID == svc.ID }); i >= 0 {
		placed = p.Services[i]
	}
	only := placed.DataOn
	if volumes == 0 {
		// A model's copy counts as its data here, and any machine can have one.
		only = nil
	}
	if on == "" {
		on = placed.PinnedNode
	}
	if on != "" {
		only = []string{on}
	}
	freeNow, err := s.memoryFreeNow(ctx, p.Nodes)
	if err != nil {
		return nil, err
	}

	var machines []memoryFree
	for _, n := range p.Nodes {
		if n.K8sName == "" || (only == nil && !n.TakesWorkloads) || (only != nil && !slices.Contains(only, n.K8sName)) {
			continue
		}
		m := memoryFree{name: n.Name, room: n.AllocatableMemory - n.RequestedMemory, free: -1}
		if free, ok := freeNow[n.ID]; ok {
			m.free = free
		}
		if volumes > 0 || svc.Restricted {
			for _, pod := range placed.Pods {
				if pod.Node == n.K8sName {
					m.room += placed.MemoryRequest
					if m.free >= 0 {
						m.free += placed.MemoryRequest
					}
				}
			}
		}
		machines = append(machines, m)
	}
	return memoryNotes(svc, machines, only != nil), nil
}

// memoryFreeNow is what each machine has free by its latest reading, for those
// read recently.
func (s *PlacementService) memoryFreeNow(ctx context.Context, nodes []PlacementNode) (map[uuid.UUID]int64, error) {
	ids := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	var rows []db.NodeMetricSample
	if err := s.db.WithContext(ctx).Where("node_id IN ? AND resolution = ? AND at > ?", ids, db.MetricRaw, time.Now().Add(-recentSample)).
		Order("at").Find(&rows).Error; err != nil {
		return nil, err
	}
	free := map[uuid.UUID]int64{}
	for _, r := range rows {
		free[r.NodeID] = r.MemTotal - r.MemUsed
	}
	return free, nil
}

// memoryNotes sets what a service asks for against the machines it may run on.
// held is whether it is held to them.
func memoryNotes(svc *db.Service, machines []memoryFree, held bool) []MemoryNote {
	if len(machines) == 0 {
		return nil
	}
	request, limit := memoryBytes(svc.MemoryRequest), memoryBytes(svc.MemoryLimit)
	roomiest := slices.MaxFunc(machines, func(a, b memoryFree) int { return sign(a.room - b.room) })
	if request > roomiest.room {
		left := "nothing"
		if roomiest.room > 0 {
			left = humanBytes(roomiest.room)
		}
		msg := fmt.Sprintf("It asks for %s of memory, and no machine has that left to give. %s has the most, %s.", humanBytes(request), roomiest.name, left)
		if held {
			msg = fmt.Sprintf("It asks for %s of memory, and %s, where it has to run, has %s left to give.", humanBytes(request), roomiest.name, left)
		}
		return []MemoryNote{{Kind: MemoryNoRoom, Message: msg + " Lower its memory request, or make room there first."}}
	}

	freest := memoryFree{free: -1}
	for _, m := range machines {
		if m.room < request {
			continue
		}
		if m.free < 0 {
			return nil // one that may well have the memory
		}
		if m.free > freest.free {
			freest = m
		}
	}
	// Running already, it has shown that it fits.
	if limit == 0 || limit <= freest.free || svc.Status == db.ServiceRunning {
		return nil
	}
	return []MemoryNote{{Kind: MemoryTight, Message: fmt.Sprintf(
		"It may use up to %s of memory, and %s has %s free now. If it uses it all, the machine runs out and something on it is stopped.",
		humanBytes(limit), freest.name, humanBytes(freest.free))}}
}

// memoryBytes reads a memory quantity; 0 for none, or one that is not valid.
func memoryBytes(q string) int64 {
	v, err := resource.ParseQuantity(q)
	if err != nil {
		return 0
	}
	return v.Value()
}

// modelMemory is the memory limit an app needs at the least to load files of
// this size, with room for the app itself, in steps of 256 MiB.
func modelMemory(files int64) string {
	const step = 256 << 20
	mib := (files + step + step - 1) / step * 256
	if mib%1024 == 0 {
		return fmt.Sprintf("%dGi", mib/1024)
	}
	return fmt.Sprintf("%dMi", mib)
}
