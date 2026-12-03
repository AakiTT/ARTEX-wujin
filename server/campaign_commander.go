package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// commanderSystem combines the editable SRC doctrine (DB prompt override when
// present) with the code-owned action schema, so prompt edits can never break
// the tool contract. A URL-scoped campaign also gets an explicit scope
// constraint: the doctrine's "collect assets first" step must not expand a
// single-URL engagement into subdomain/IP/port scanning.
func commanderSystem(maxActions int, campaignGoal string) string {
	doctrine := agent.BuiltinPromptSeeds()["commander"]
	if agent.PromptOverride != nil {
		if o, ok := agent.PromptOverride("commander"); ok && strings.TrimSpace(o) != "" {
			doctrine = o
		}
	}
	system := doctrine + "\n\n" + fmt.Sprintf(commanderActionSchema, maxActions) + "\n\n" + agent.SRCComplianceRules
	if hasURLScope(campaignGoal) && !wantsFullAssetCollection(campaignGoal) {
		system += "\n\n【本战役范围约束】战役目标只指定了 URL，未要求资产收集。只围绕该 URL 的同站路径、页面、JS、API 端点与参数工作；禁止 spawn_task 派发子域名枚举、IP 段扫描、端口扫描类任务，禁止在任务目标里写这些内容。"
	}
	return system
}

const commanderActionSchema = `
输出要求：只返回一个 JSON 对象，不要 Markdown 代码块，不要多余文字。
{"note":"一句话态势判断","actions":[ ... ]}
没有动作时返回 {"note":"...","actions":[]}。

可用动作（最多 %d 个）：
- {"action":"spawn_task","description":"...","goal":"...","external_code":"asset-01","priority":5,"agent_key":"worker_scout|worker_soldier|worker_general","llm_profile_id":0,"reason":"..."}
- {"action":"pause_task","task_id":123,"reason":"..."}
- {"action":"resume_task","task_id":123,"reason":"..."}
- {"action":"park_task","task_id":123,"reason":"..."}
- {"action":"hint","task_id":123,"content":"...","reason":"..."}
- {"action":"intel","target_task_id":123,"kind":"technique|cred|warning|hint","content":"...","reason":"..."}
- {"action":"handover","title":"...","content":"...","reason":"..."}
- {"action":"mark_campaign_done","reason":"..."}
`

type commanderAction struct {
	Action       string `json:"action"`
	Description  string `json:"description"`
	Goal         string `json:"goal"`
	ExternalCode string `json:"external_code"`
	Priority     int    `json:"priority"`
	AgentKey     string `json:"agent_key"`
	TaskID       int64  `json:"task_id"`
	TargetTaskID int64  `json:"target_task_id"`
	Kind         string `json:"kind"`
	Content      string `json:"content"`
	Title        string `json:"title"`
	Reason       string `json:"reason"`
	WorkerCount  int    `json:"worker_count"`
	TimeoutSecs  int    `json:"timeout_seconds"`
	LLMProfileID int64  `json:"llm_profile_id"`
}

type commanderPlan struct {
	Note    string            `json:"note"`
	Actions []commanderAction `json:"actions"`
}

// commanderProvider resolves the provider for a campaign commander.
func (s *Server) commanderProvider(c *db.Campaign) (llm.Provider, string, bool) {
	if c.CommanderProfileID != nil && *c.CommanderProfileID > 0 {
		prov, cfg, ok := s.providerForProfile(*c.CommanderProfileID)
		if !ok {
			return nil, "", false
		}
		return prov, cfg.Model, true
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if !s.llmOn || s.llmProv == nil {
		return nil, "", false
	}
	return s.llmProv, s.llmCfg.Model, true
}

// runCommanderTurn performs one bounded commander decision cycle.
func (s *Server) runCommanderTurn(ctx context.Context, c *db.Campaign) {
	rt := s.campaignRuntimeFor(c.ID)
	if rt == nil {
		return
	}
	if !rt.turnMu.TryLock() {
		return // a turn is already in flight; the next wake will pick up state
	}
	defer rt.turnMu.Unlock()
	// Token guard: event bursts (several task results in a row) must not turn
	// into back-to-back LLM calls. Heartbeat/manual wake still recover.
	if !rt.lastTurn.IsZero() && time.Since(rt.lastTurn) < 20*time.Second {
		return
	}
	rt.lastTurn = time.Now()

	if err := s.enforceCampaignBudget(ctx, c); err != nil {
		return
	}

	board, err := s.m.pg.GetCampaignBoard(c.ID)
	if err != nil || board == nil {
		return
	}
	handover, _ := s.m.pg.LatestHandover(c.ID, 0, "campaign", "")
	provider, _, ok := s.commanderProvider(c)
	if !ok {
		log.Printf("[campaign %d] commander skipped: no LLM provider configured", c.ID)
		return
	}

	userPrompt := s.buildCommanderPrompt(c, board, handover)
	maxActions := c.MaxActionsPerWake
	if maxActions <= 0 {
		maxActions = 6
	}
	system := commanderSystem(maxActions, c.Goal)

	runCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	text, stop, usage, err := commanderComplete(runCtx, provider, system, userPrompt)
	s.addCommanderUsage(c.ID, usage)
	if err != nil {
		log.Printf("[campaign %d] commander LLM failed: %v", c.ID, err)
		_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "error", "commander_llm", "指挥官模型调用失败："+err.Error())
		return
	}
	plan, err := parseCommanderPlan(text)
	if err != nil {
		log.Printf("[campaign %d] commander plan parse failed: %v stop=%s text=%q", c.ID, err, stop, truncateForLog(text, 400))
		_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "warn", "commander_parse", "指挥官输出无法解析："+err.Error())
		return
	}
	s.applyCommanderPlan(ctx, c, plan, maxActions)
}

var errCommanderEmptyResponse = errors.New("commander returned an empty response")

// commanderComplete runs one non-streaming commander completion. The commander
// must answer with a single JSON object, so thinking is disabled and
// temperature pinned to 0. Some gateways still put the whole answer into
// reasoning_content and leave content empty; commanderMessageText falls back to
// the thinking blocks, and a genuinely empty turn is retried once.
func commanderComplete(ctx context.Context, provider llm.Provider, system, prompt string) (string, string, llm.Usage, error) {
	var usage llm.Usage
	var stop string
	for attempt := 0; attempt < 2; attempt++ {
		zero := 0.0
		msg, finish, use, err := provider.Complete(ctx, llm.CompletionRequest{
			System:      []string{system},
			Messages:    []llm.Message{llm.UserText(prompt)},
			MaxTokens:   4000,
			Thinking:    "disabled",
			Temperature: &zero,
		})
		if use.InputTokens+use.OutputTokens > 0 {
			usage = use
		}
		stop = finish
		if err != nil {
			return "", stop, usage, err
		}
		if text := commanderMessageText(msg); strings.TrimSpace(text) != "" {
			return text, stop, usage, nil
		}
		if ctx.Err() != nil {
			return "", stop, usage, ctx.Err()
		}
	}
	return "", stop, usage, errCommanderEmptyResponse
}

// commanderMessageText prefers the assistant text blocks and falls back to the
// thinking blocks, so a reasoning-only gateway response is still parseable.
func commanderMessageText(msg llm.Message) string {
	if text := strings.TrimSpace(msg.Text()); text != "" {
		return text
	}
	var sb strings.Builder
	for _, b := range msg.Content {
		if b.Type == llm.BlockThinking {
			sb.WriteString(b.Thinking)
		}
	}
	return sb.String()
}

func (s *Server) buildCommanderPrompt(c *db.Campaign, board *db.CampaignBoard, handover *db.HandoverDoc) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "战役 #%d：%s\n目标：%s\n范围说明：%s\n", c.ID, c.Name, c.Goal, c.Description)
	if handover != nil && strings.TrimSpace(handover.Body) != "" {
		sb.WriteString("\n【上一任指挥官的交接】\n")
		sb.WriteString(handover.Body)
		sb.WriteString("\n")
	}
	sb.WriteString("\n【当前战况板】\n")
	sb.WriteString(renderCampaignBoardText(board))
	sb.WriteString("\n请基于真实数据决策。没有明确收益就返回空 actions。")
	return truncateForLog(sb.String(), 12000)
}

// campaignDecisionSeen reports whether an equivalent action was already recorded
// within the window. Heartbeat wakes otherwise re-emit the same note/hint/intel
// every couple of minutes, inflating the decision log and prompt context.
func (s *Server) campaignDecisionSeen(campaignID int64, action string, within time.Duration, match func(*db.CampaignDecision, commanderAction) bool) bool {
	decisions, err := s.m.pg.ListCampaignDecisions(campaignID, 50)
	if err != nil {
		return false
	}
	cutoff := time.Now().Add(-within).Unix()
	for _, d := range decisions {
		if d.Action != action || d.CreatedAt < cutoff {
			continue
		}
		var a commanderAction
		_ = json.Unmarshal(d.Payload, &a)
		if match(d, a) {
			return true
		}
	}
	return false
}

func (s *Server) applyCommanderPlan(ctx context.Context, c *db.Campaign, plan commanderPlan, maxActions int) {
	if plan.Note != "" {
		dup := s.campaignDecisionSeen(c.ID, "note", 30*time.Minute, func(d *db.CampaignDecision, _ commanderAction) bool {
			return strings.TrimSpace(d.Reason) == strings.TrimSpace(plan.Note)
		})
		if !dup {
			_, _ = s.m.pg.AppendCampaignDecision(c.ID, "note", nil, plan.Note, "ok")
		}
	}
	if len(plan.Actions) > maxActions {
		plan.Actions = plan.Actions[:maxActions]
	}
	for _, act := range plan.Actions {
		if ctx.Err() != nil {
			return
		}
		cur, _ := s.m.pg.GetCampaign(c.ID)
		if cur == nil || cur.Status != db.CampaignRunning {
			status := "missing"
			if cur != nil {
				status = cur.Status
			}
			log.Printf("[campaign %d] action %s skipped: campaign status=%s", c.ID, act.Action, status)
			return
		}
		result := s.executeCommanderAction(ctx, c, act)
		payload, _ := json.Marshal(act)
		_, _ = s.m.pg.AppendCampaignDecision(c.ID, act.Action, payload, act.Reason, result)
		if strings.HasPrefix(result, "error:") {
			log.Printf("[campaign %d] action %s failed: %s", c.ID, act.Action, result)
		}
	}
}

func (s *Server) executeCommanderAction(ctx context.Context, c *db.Campaign, act commanderAction) string {
	switch act.Action {
	case "spawn_task":
		return s.commanderSpawnTask(ctx, c, act)
	case "pause_task":
		return s.commanderControlTask(c, act.TaskID, "pause")
	case "resume_task":
		return s.commanderControlTask(c, act.TaskID, "resume")
	case "park_task":
		if act.TaskID <= 0 {
			return "error: task_id required"
		}
		parked := true
		reason := act.Reason
		if reason == "" {
			reason = "commander parked"
		}
		if _, err := s.m.pg.UpdateCampaignTask(c.ID, act.TaskID, nil, nil, &parked, &reason, nil); err != nil {
			return "error: " + err.Error()
		}
		return "ok: parked"
	case "hint":
		if act.TaskID <= 0 || strings.TrimSpace(act.Content) == "" {
			return "error: task_id and content required"
		}
		if s.campaignDecisionSeen(c.ID, "hint", 30*time.Minute, func(_ *db.CampaignDecision, a commanderAction) bool {
			return a.TaskID == act.TaskID && strings.TrimSpace(a.Content) == strings.TrimSpace(act.Content)
		}) {
			return "skipped: duplicate hint"
		}
		t, ok := s.m.Task(strconv.FormatInt(act.TaskID, 10))
		if !ok {
			return "error: task not found"
		}
		if _, err := t.Store.AddNode(db.KindHint, map[string]any{"text": act.Content}, 0, "active", "commander", nil); err != nil {
			return "error: " + err.Error()
		}
		return "ok: hint written"
	case "intel":
		if strings.TrimSpace(act.Content) == "" {
			return "error: content required"
		}
		if s.campaignDecisionSeen(c.ID, "intel", 30*time.Minute, func(_ *db.CampaignDecision, a commanderAction) bool {
			return a.TargetTaskID == act.TargetTaskID && strings.TrimSpace(a.Content) == strings.TrimSpace(act.Content)
		}) {
			return "skipped: duplicate intel"
		}
		if _, err := s.m.pg.AddCampaignIntel(c.ID, 0, act.TargetTaskID, act.Kind, act.Content, "commander"); err != nil {
			return "error: " + err.Error()
		}
		if act.TargetTaskID > 0 {
			if t, ok := s.m.Task(strconv.FormatInt(act.TargetTaskID, 10)); ok {
				_, _ = t.Store.AddNode(db.KindHint, map[string]any{"text": act.Content}, 0, "active", "commander-intel", nil)
			}
		}
		return "ok: intel stored"
	case "handover":
		if strings.TrimSpace(act.Content) == "" {
			return "error: content required"
		}
		title := act.Title
		if title == "" {
			title = "campaign handover"
		}
		if _, err := s.m.pg.CreateHandover(db.HandoverInput{
			CampaignID: c.ID, Scope: "campaign", Title: title, Body: act.Content, CreatedBy: "commander",
		}); err != nil {
			return "error: " + err.Error()
		}
		return "ok: handover written"
	case "mark_campaign_done":
		if _, err := s.m.pg.SetCampaignStatus(c.ID, db.CampaignDone); err != nil {
			return "error: " + err.Error()
		}
		s.stopCampaignRuntime(c.ID)
		return "ok: campaign done"
	case "", "noop":
		return "ok: noop"
	default:
		return "error: unknown action " + act.Action
	}
}

func (s *Server) commanderSpawnTask(ctx context.Context, c *db.Campaign, act commanderAction) string {
	goal := strings.TrimSpace(act.Goal)
	if goal == "" {
		return "error: goal required"
	}
	desc := strings.TrimSpace(act.Description)
	if desc == "" {
		desc = goal
	}
	// Hard scope guard: the prompt already tells the commander not to expand a
	// URL-only campaign, but a model can ignore it. Refuse the action outright
	// rather than relying on prompt compliance.
	if hasURLScope(c.Goal) && !wantsFullAssetCollection(c.Goal) && mentionsAssetExpansion(desc+" "+goal) {
		return "error: URL 聚焦战役禁止派发子域名/IP/端口收集任务"
	}
	if host := outOfScopeHost(c.Goal, desc+" "+goal); host != "" {
		return "error: 目标主机 " + host + " 不在战役授权范围内"
	}
	agentKey := strings.TrimSpace(act.AgentKey)
	if agentKey == "" {
		agentKey = "worker_soldier"
	}
	profileID := act.LLMProfileID
	workers := act.WorkerCount
	if p, w, ok := campaignPoolFor(c, agentKey); ok {
		if profileID <= 0 {
			profileID = p
		}
		if workers <= 0 {
			workers = w
		}
	}
	if profileID <= 0 {
		if active, err := s.m.pg.ActiveProfile(); err == nil && active != nil {
			profileID = active.ID
		}
	}
	if workers <= 0 {
		workers = 1
	}
	var poolsJSON []byte
	if profileID > 0 {
		poolsJSON, _ = json.Marshal([]map[string]any{{
			"agent_key": agentKey, "profile_id": profileID, "workers": workers,
		}})
	}
	// Enforce the campaign parallel-task cap.
	tasks, err := s.m.pg.ListCampaignTasks(c.ID)
	if err != nil {
		return "error: " + err.Error()
	}
	running := 0
	for _, ct := range tasks {
		if !db.IsTerminal(ct.TaskStatus) && !ct.TaskPaused {
			running++
		}
		if act.ExternalCode != "" && ct.ExternalCode == act.ExternalCode && !ct.Parked {
			return "skipped: duplicate external_code " + act.ExternalCode
		}
	}
	// Spawn rate limit (per campaign, sliding hour).
	if c.MaxSpawnsPerHour > 0 {
		if n, err := s.m.pg.CountRecentCampaignTasks(c.ID, time.Now().Add(-time.Hour)); err == nil && n >= c.MaxSpawnsPerHour {
			return fmt.Sprintf("skipped: max_spawns_per_hour=%d reached", c.MaxSpawnsPerHour)
		}
	}
	if c.MaxParallelTasks > 0 && running >= c.MaxParallelTasks {
		return fmt.Sprintf("skipped: max_parallel_tasks=%d reached", c.MaxParallelTasks)
	}
	t, err := s.m.CreateTaskWithOptions(desc, goal, db.TaskCreateOptions{
		CampaignID:     c.ID,
		WorkerCount:    workers,
		WorkerPools:    poolsJSON,
		LLMProfileIDs:  profileIDs(profileID),
		TimeoutSeconds: act.TimeoutSecs,
	})
	if err != nil {
		return "error: " + err.Error()
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	if _, err := s.m.pg.AttachCampaignTaskWithAgent(c.ID, taskID, agentKey, act.ExternalCode, act.Priority, act.Reason); err != nil {
		return "error: attach: " + err.Error()
	}
	s.launchTask(t, desc+" "+goal, false)
	return fmt.Sprintf("ok: spawned task #%s squad=%s profile=%d workers=%d", t.ID, agentKey, profileID, workers)
}

func profileIDs(id int64) []int64 {
	if id <= 0 {
		return nil
	}
	return []int64{id}
}

type campaignWorkerPool struct {
	AgentKey  string `json:"agent_key"`
	ProfileID int64  `json:"profile_id"`
	Workers   int    `json:"workers"`
}

func campaignPoolFor(c *db.Campaign, agentKey string) (profileID int64, workers int, ok bool) {
	if c == nil || len(c.DefaultWorkerPools) == 0 {
		return 0, 0, false
	}
	var pools []campaignWorkerPool
	if err := json.Unmarshal(c.DefaultWorkerPools, &pools); err != nil {
		return 0, 0, false
	}
	for _, p := range pools {
		if strings.TrimSpace(p.AgentKey) == agentKey {
			return p.ProfileID, p.Workers, true
		}
	}
	return 0, 0, false
}

func (s *Server) commanderControlTask(c *db.Campaign, taskID int64, action string) string {
	if taskID <= 0 {
		return "error: task_id required"
	}
	t, ok := s.m.Task(strconv.FormatInt(taskID, 10))
	if !ok {
		return "error: task not found"
	}
	if action == "resume" {
		lifecycle := t.lifecycleSnapshot()
		if !lifecycle.Paused && !s.engine.IsPaused(t.ID) && !lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			return "ok: already running"
		}
	}
	res, err := s.applyTaskControl(t, action)
	if err != nil {
		return "error: " + err.Error()
	}
	if action == "pause" {
		_ = s.m.pg.SetCampaignTaskPauseFlag(c.ID, taskID, true)
	} else if action == "resume" {
		_ = s.m.pg.SetCampaignTaskPauseFlag(c.ID, taskID, false)
	}
	return fmt.Sprintf("ok: status=%s paused=%v queued=%v", res.Status, res.Paused, res.Queued)
}

func (s *Server) enforceCampaignBudget(ctx context.Context, c *db.Campaign) error {
	if c.TokenBudget <= 0 {
		return nil
	}
	if total, err := s.m.pg.SyncCampaignTokenUsage(c.ID); err == nil {
		c.TokenUsed = total
	}
	if c.TokenUsed >= c.TokenBudget {
		if c.Status == db.CampaignRunning {
			s.stopCampaignForBudget(c)
		}
		return errors.New("campaign budget exhausted")
	}
	if c.TokenUsed*100/c.TokenBudget >= 80 {
		_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "warn", "budget_80",
			fmt.Sprintf("token 预算已使用 %d/%d", c.TokenUsed, c.TokenBudget))
	}
	return nil
}

func (s *Server) addCommanderUsage(campaignID int64, u llm.Usage) {
	total := int64(u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheWriteTokens)
	if total > 0 {
		_ = s.m.pg.AddCampaignTokenUsage(campaignID, total)
	}
}

func parseCommanderPlan(text string) (commanderPlan, error) {
	start := strings.Index(text, "{")
	if start < 0 {
		return commanderPlan{}, errors.New("no JSON object in response")
	}
	var plan commanderPlan
	dec := json.NewDecoder(strings.NewReader(text[start:]))
	if err := dec.Decode(&plan); err != nil {
		return commanderPlan{}, err
	}
	return plan, nil
}

func truncateForLog(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// campaignCommanderChat lets a human ask the commander for a decision cycle with
// an extra instruction appended to the board.
func (s *Server) campaignCommanderChat(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	// A human instruction is an explicit "continue" signal. Reopen a finished or
	// stopped campaign first, otherwise every action below is silently dropped by
	// the running-status guard and the user sees a note that never executes.
	c, reopened := s.reopenCampaignForHuman(c)
	s.markCampaignManualWake(c.ID)
	if _, _, ok := s.commanderProvider(c); !ok {
		writeErr(w, http.StatusServiceUnavailable, errCampaignCommanderUnavailable.Error())
		return
	}
	board, err := s.m.pg.GetCampaignBoard(c.ID)
	if err != nil || board == nil {
		writeErr(w, http.StatusInternalServerError, "board unavailable")
		return
	}
	handover, _ := s.m.pg.LatestHandover(c.ID, 0, "campaign", "")
	provider, _, ok := s.commanderProvider(c)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, errCampaignCommanderUnavailable.Error())
		return
	}
	maxActions := c.MaxActionsPerWake
	if maxActions <= 0 {
		maxActions = 6
	}
	prompt := s.buildCommanderPrompt(c, board, handover) + "\n\n【人类指令】\n" + req.Message
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	text, _, usage, err := commanderComplete(ctx, provider, commanderSystem(maxActions, c.Goal), prompt)
	s.addCommanderUsage(c.ID, usage)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	plan, err := parseCommanderPlan(text)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"reply": text, "parsed": false, "error": err.Error()})
		return
	}
	// The supervisor may have auto-closed the campaign while the LLM call was in
	// flight (all tasks terminal → done). Reopen once more so this human plan's
	// actions actually execute.
	if len(plan.Actions) > 0 {
		if cur, _ := s.m.pg.GetCampaign(c.ID); cur != nil && cur.Status != db.CampaignRunning {
			if updated, ok := s.reopenCampaignForHuman(cur); ok {
				c = updated
				reopened = true
				s.markCampaignManualWake(updated.ID)
			}
		}
	}
	s.applyCommanderPlan(r.Context(), c, plan, maxActions)
	writeJSON(w, http.StatusOK, map[string]any{"reply": plan.Note, "actions": plan.Actions, "parsed": true, "reopened": reopened})
}
