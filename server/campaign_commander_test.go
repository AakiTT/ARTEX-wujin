package server

import (
	"context"
	"errors"
	"iter"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

type campaignFakeProvider struct {
	content string
	calls   int
}

func (p *campaignFakeProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(p.content)}}, "stop",
		llm.Usage{InputTokens: 10, OutputTokens: 5}, nil
}

func (p *campaignFakeProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("test expects non-streaming"))
	}
}

func TestParseCommanderPlan(t *testing.T) {
	plan, err := parseCommanderPlan("```json\n{\"note\":\"n\",\"actions\":[{\"action\":\"hint\",\"task_id\":2,\"content\":\"x\"}]}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Note != "n" || len(plan.Actions) != 1 || plan.Actions[0].TaskID != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if _, err := parseCommanderPlan("no json here"); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestRenderCampaignBoardText(t *testing.T) {
	b := &db.CampaignBoard{
		Campaign: &db.Campaign{ID: 7, Name: "src", Status: db.CampaignRunning, Goal: "g", TokenBudget: 100, TokenUsed: 40},
		Tasks: []db.CampaignTaskBoardRow{{
			TaskID: 3, ExternalCode: "asset-01", TaskName: "asset", Status: "running",
			OpenIntents: 2, RunningIntents: 1, Facts: 4, Findings: 1, High: 1, LastActivityAt: time.Now().Unix(),
		}},
		Assets: db.CampaignAssetSummary{ScopeTotal: 5, LinkedAssets: 4, TestedAssets: 3, Untested: 1},
	}
	text := renderCampaignBoardText(b)
	for _, want := range []string{"CAMPAIGN #7", "asset-01", "assets: scope=5", "budget: 40/100"} {
		if !strings.Contains(text, want) {
			t.Fatalf("board text missing %q:\n%s", want, text)
		}
	}
}

func campaignTestServer(t *testing.T) (*Server, *db.DB, *db.Task) {
	t.Helper()
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("requires isolated ARTEX_PG_DSN")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	td := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		ctx: ctx, m: &Manager{pg: pg, dir: td, tasks: map[string]*Task{}},
		campaignRuntimes: map[int64]*campaignRuntime{},
	}
	t.Cleanup(func() {
		cancel()
		pg.Close()
	})
	pt, err := pg.CreateTaskWithOptions("campaign commander test task", "test goal", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rt := taskFromPG(pt, pg.Exploration(pt.ExplorationID), nil)
	s.m.tasks[rt.ID] = rt
	t.Cleanup(func() {
		_ = pg.DeleteTask(pt.ID)
	})
	return s, pg, pt
}

func TestRunCommanderTurnHintAndHandover(t *testing.T) {
	s, pg, pt := campaignTestServer(t)
	c, err := pg.CreateCampaign(db.CampaignInput{Name: "src-test", Goal: "assess example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pg.SoftDeleteCampaign(c.ID) }()
	if _, err := pg.AttachCampaignTask(c.ID, pt.ID, "asset-01", 10, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SetCampaignStatus(c.ID, db.CampaignRunning); err != nil {
		t.Fatal(err)
	}
	c, _ = pg.GetCampaign(c.ID)
	s.campaignRuntimes[c.ID] = &campaignRuntime{campaignID: c.ID, ctx: s.ctx, wake: make(chan struct{}, 1)}
	prov := &campaignFakeProvider{content: `{"note":"phase","actions":[
{"action":"hint","task_id":` + itoa(pt.ID) + `,"content":"enumerate subdomains first","reason":"src"},
{"action":"handover","title":"phase 1","content":"next: asset coverage","reason":"boundary"}]}`}
	s.llmProv = prov
	s.llmOn = true
	s.llmCfg = agent.Config{Model: "fake"}

	s.runCommanderTurn(s.ctx, c)

	decisions, err := pg.ListCampaignDecisions(c.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 3 {
		t.Fatalf("want 3 decisions, got %d: %+v", len(decisions), decisions)
	}
	h, err := pg.LatestHandover(c.ID, 0, "campaign", "")
	if err != nil || h == nil || h.Body != "next: asset coverage" {
		t.Fatalf("handover missing: %+v err=%v", h, err)
	}
	hints, err := s.m.tasks[itoa(pt.ID)].Store.ListByKind(db.KindHint, 10)
	if err != nil || len(hints) != 1 {
		t.Fatalf("want 1 hint, got %d err=%v", len(hints), err)
	}
}

func TestCampaignBudgetHardStop(t *testing.T) {
	s, pg, pt := campaignTestServer(t)
	c, err := pg.CreateCampaign(db.CampaignInput{Name: "src-budget", Goal: "assess", TokenBudget: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pg.SoftDeleteCampaign(c.ID) }()
	if _, err := pg.AttachCampaignTask(c.ID, pt.ID, "asset-01", 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SetCampaignStatus(c.ID, db.CampaignRunning); err != nil {
		t.Fatal(err)
	}
	if err := pg.AddCampaignTokenUsage(c.ID, 100); err != nil {
		t.Fatal(err)
	}
	c, _ = pg.GetCampaign(c.ID)
	s.campaignRuntimes[c.ID] = &campaignRuntime{campaignID: c.ID, ctx: s.ctx, wake: make(chan struct{}, 1)}
	s.llmProv = &campaignFakeProvider{content: `{"note":"should not be called","actions":[]}`}
	s.llmOn = true
	s.llmCfg = agent.Config{Model: "fake"}

	s.runCommanderTurn(s.ctx, c)

	got, _ := pg.GetCampaign(c.ID)
	if got == nil || got.Status != db.CampaignPaused {
		t.Fatalf("campaign should be paused, got %+v", got)
	}
	alerts, err := pg.ListOpenCampaignAlerts(c.ID, 10)
	if err != nil || len(alerts) == 0 || alerts[0].Kind != "budget_exhausted" {
		t.Fatalf("want budget alert, got %+v err=%v", alerts, err)
	}
	if s.llmProv.(*campaignFakeProvider).calls != 0 {
		t.Fatal("commander LLM must not be called after budget exhaustion")
	}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}
