package service

import (
	"testing"

	"github.com/meshploy/packages/db"
	"github.com/stretchr/testify/require"
)

func TestMemoryNotes(t *testing.T) {
	const gib = 1 << 30
	app := func(request, limit string) *db.Service {
		return &db.Service{MemoryRequest: request, MemoryLimit: limit, Status: db.ServiceStopped}
	}
	kinds := func(svc *db.Service, held bool, machines ...memoryFree) (out []string) {
		for _, n := range memoryNotes(svc, machines, held) {
			out = append(out, n.Kind)
		}
		return out
	}

	require.Empty(t, kinds(app("4Gi", "4Gi"), false), "nothing is known about any machine")
	require.Empty(t, kinds(app("1Gi", "2Gi"), false, memoryFree{"a", 2 * gib, 3 * gib}))
	require.Equal(t, []string{MemoryNoRoom}, kinds(app("3Gi", "4Gi"), false, memoryFree{"a", 2 * gib, 8 * gib}, memoryFree{"b", gib, 8 * gib}))
	require.Empty(t, kinds(app("3Gi", "4Gi"), false, memoryFree{"a", 2 * gib, 8 * gib}, memoryFree{"b", 4 * gib, 8 * gib}), "it fits on one of them")
	require.Equal(t, []string{MemoryTight}, kinds(app("1Gi", "4Gi"), false, memoryFree{"a", 2 * gib, 3 * gib}))
	// b has the memory but not the room, so it is a that counts.
	require.Equal(t, []string{MemoryTight}, kinds(app("1Gi", "4Gi"), false, memoryFree{"a", 2 * gib, 3 * gib}, memoryFree{"b", 0, 9 * gib}))
	require.Empty(t, kinds(app("1Gi", "4Gi"), false, memoryFree{"a", 2 * gib, 3 * gib}, memoryFree{"b", 2 * gib, -1}), "no reading is no warning")
	require.Empty(t, kinds(app("1Gi", ""), false, memoryFree{"a", 2 * gib, gib}))

	running := app("1Gi", "4Gi")
	running.Status = db.ServiceRunning
	require.Empty(t, kinds(running, false, memoryFree{"a", 2 * gib, 3 * gib}), "it runs there already")

	held := memoryNotes(app("3Gi", "4Gi"), []memoryFree{{"box", -gib, gib}}, true)
	require.Contains(t, held[0].Message, "box, where it has to run, has nothing left to give")
}

func TestModelMemory(t *testing.T) {
	for files, want := range map[int64]string{
		1:          "512Mi",
		260694151:  "512Mi",
		300 << 20:  "768Mi",
		700 << 20:  "1Gi",
		2000 << 20: "2304Mi",
		3 << 30:    "3328Mi",
	} {
		require.Equal(t, want, modelMemory(files), "%d", files)
	}
	big := db.Service{MemoryLimit: "512Mi"}
	hints := hintsFor(big, nil, StackFacts{}, nil, 700<<20)
	require.Len(t, hints, 1)
	require.Equal(t, HintMemory, hints[0].Kind)
	require.Equal(t, "1Gi", hints[0].Fixes[0].Value)
	require.Empty(t, hintsFor(big, nil, StackFacts{}, nil, 200<<20))
	require.Empty(t, hintsFor(db.Service{}, nil, StackFacts{}, nil, 700<<20), "no limit to be over")
	// Only one piece of advice about memory, the one that asks for the most.
	require.Len(t, hintsFor(big, nil, StackFacts{Heavy: []string{"torch"}}, nil, 700<<20), 1)
}
