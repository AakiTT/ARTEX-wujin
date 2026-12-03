package db

import (
	"os"
	"testing"
)

func campaignTestDB(t *testing.T) *DB {
	t.Helper()
	if os.Getenv("ARTEX_PG_DSN") == "" {
		t.Skip("requires isolated ARTEX_PG_DSN")
	}
	dsn, _, err := DSN()
	if err != nil {
		t.Skipf("test postgres not configured: %v", err)
	}
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestCampaignLifecycleBoardAndCleanup(t *testing.T) {
	d := campaignTestDB(t)
	c, err := d.CreateCampaign(CampaignInput{Name: "src-db-test", Goal: "assess example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == 0 || c.Status != CampaignDraft || c.MaxParallelTasks != 3 {
		t.Fatalf("unexpected campaign defaults: %+v", c)
	}
	task, err := d.CreateTaskWithOptions("db campaign task", "test goal", TaskCreateOptions{CampaignID: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.SoftDeleteCampaign(c.ID)
		_ = d.DeleteTask(task.ID)
	})
	ct, err := d.AttachCampaignTask(c.ID, task.ID, "asset-01", 7, "first")
	if err != nil {
		t.Fatal(err)
	}
	if ct.ExternalCode != "asset-01" || ct.Priority != 7 || ct.TaskStatus == "" {
		t.Fatalf("unexpected campaign task: %+v", ct)
	}
	list, err := d.ListCampaignTasks(c.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list tasks: %v %+v", err, list)
	}
	board, err := d.GetCampaignBoard(c.ID)
	if err != nil || board == nil || len(board.Tasks) != 1 {
		t.Fatalf("board: %v %+v", err, board)
	}
	if board.Campaign.TaskCount != 1 {
		t.Fatalf("want task_count 1, got %d", board.Campaign.TaskCount)
	}
	// Task row carries the campaign id.
	got, err := d.GetTask(task.ID)
	if err != nil || got == nil || got.CampaignID != c.ID {
		t.Fatalf("task campaign id: %+v err=%v", got, err)
	}
}

func TestCampaignHandoverIntelDecisions(t *testing.T) {
	d := campaignTestDB(t)
	c, err := d.CreateCampaign(CampaignInput{Name: "src-db-audit", Goal: "assess"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.SoftDeleteCampaign(c.ID) })

	h1, err := d.CreateHandover(HandoverInput{CampaignID: c.ID, Scope: "campaign", Title: "v1", Body: "phase one", CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := d.CreateHandover(HandoverInput{CampaignID: c.ID, Scope: "campaign", Title: "v2", Body: "phase two", CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if h1.Version != 1 || h2.Version != 2 {
		t.Fatalf("versions: %d %d", h1.Version, h2.Version)
	}
	refreshed, err := d.GetHandover(h1.ID)
	if err != nil || refreshed == nil || refreshed.SupersededBy == nil || *refreshed.SupersededBy != h2.ID {
		t.Fatalf("previous handover not superseded: %+v err=%v", refreshed, err)
	}
	latest, err := d.LatestHandover(c.ID, 0, "campaign", "")
	if err != nil || latest == nil || latest.Body != "phase two" {
		t.Fatalf("latest handover: %+v err=%v", latest, err)
	}

	i1, err := d.AddCampaignIntel(c.ID, 0, 0, "technique", "same intel", "test")
	if err != nil {
		t.Fatal(err)
	}
	i2, err := d.AddCampaignIntel(c.ID, 0, 0, "technique", "same intel", "test")
	if err != nil {
		t.Fatal(err)
	}
	if i1.ID != i2.ID {
		t.Fatalf("intel should dedupe: %d vs %d", i1.ID, i2.ID)
	}

	d1, err := d.AppendCampaignDecision(c.ID, "note", nil, "first", "ok")
	if err != nil {
		t.Fatal(err)
	}
	d2, err := d.AppendCampaignDecision(c.ID, "hint", nil, "second", "ok")
	if err != nil {
		t.Fatal(err)
	}
	if d1.Seq != 1 || d2.Seq != 2 {
		t.Fatalf("decision seq: %d %d", d1.Seq, d2.Seq)
	}
	decisions, err := d.ListCampaignDecisions(c.ID, 10)
	if err != nil || len(decisions) != 2 {
		t.Fatalf("decisions: %v %+v", err, decisions)
	}

	if err := d.AddCampaignTokenUsage(c.ID, 123); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetCampaign(c.ID)
	if err != nil || got.TokenUsed != 123 {
		t.Fatalf("token usage: %+v err=%v", got, err)
	}
}
