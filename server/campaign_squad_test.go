package server

import (
	"encoding/json"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestExpandWorkerSlotsCarriesSquad(t *testing.T) {
	slots, err := ExpandWorkerSlots([]WorkerPool{
		{AgentKey: "worker_scout", ProfileID: 1, Workers: 2},
		{AgentKey: "worker_general", ProfileID: 2, Workers: 1},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 3 {
		t.Fatalf("want 3 slots, got %d", len(slots))
	}
	want := []struct {
		key   string
		prof  int64
		name  string
	}{
		{"worker_scout", 1, "work#1"},
		{"worker_scout", 1, "work#2"},
		{"worker_general", 2, "work#3"},
	}
	for i, w := range want {
		if slots[i].AgentKey != w.key || slots[i].ProfileID != w.prof || slots[i].Name != w.name {
			t.Fatalf("slot %d = %+v, want %+v", i, slots[i], w)
		}
	}
}

func TestWorkerSlotsForTaskPoolOverride(t *testing.T) {
	task := &Task{WorkerPools: []byte(`[{"agent_key":"worker_general","profile_id":9,"workers":2}]`)}
	slots, err := workerSlotsForTask(task, []WorkerPool{{AgentKey: "worker_soldier", ProfileID: 1, Workers: 3}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 2 {
		t.Fatalf("task pool should win: got %d slots", len(slots))
	}
	for _, s := range slots {
		if s.AgentKey != "worker_general" || s.ProfileID != 9 {
			t.Fatalf("unexpected slot: %+v", s)
		}
	}
}

func TestCampaignPoolFor(t *testing.T) {
	raw, _ := json.Marshal([]campaignWorkerPool{
		{AgentKey: "worker_scout", ProfileID: 3, Workers: 1},
		{AgentKey: "worker_general", ProfileID: 4, Workers: 2},
	})
	c := &db.Campaign{DefaultWorkerPools: raw}
	if pid, workers, ok := campaignPoolFor(c, "worker_general"); !ok || pid != 4 || workers != 2 {
		t.Fatalf("general pool = %d/%d/%v", pid, workers, ok)
	}
	if _, _, ok := campaignPoolFor(c, "worker_soldier"); ok {
		t.Fatal("soldier should not match")
	}
}
