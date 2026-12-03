package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/db"
)

// campaignRuntime is one live campaign controller. The commander loop is
// event-driven: wake is poked by task/finding/budget changes, with a heartbeat
// as a deadlock fallback.
type campaignRuntime struct {
	campaignID int64
	ctx        context.Context
	cancel     context.CancelFunc
	wake       chan struct{}
	turnMu     sync.Mutex
	lastTurn   time.Time
	// manualWakeUnix records the last explicit human action (chat/wake/start).
	// The supervisor skips its "all tasks terminal → campaign done" auto-close
	// for a grace window so a human instruction can actually spawn new work.
	manualWakeUnix atomic.Int64
}

// campaignBootstrapGoal builds the auto-created task's description and goal.
// A campaign that only hands over URLs is tested as-is (site + endpoints +
// vulnerability verification); subdomain/IP/port collection only happens when
// the goal explicitly asks for it.
func campaignBootstrapGoal(goal string) (desc, text string) {
	if hasURLScope(goal) && !wantsFullAssetCollection(goal) {
		return "SRC 站点测试", "围绕授权范围内的指定 URL 做站点测试：爬取页面与 JS，梳理前端路由、API 端点与参数，登记站点/端点资产，并直接开展漏洞验证。默认不扩展子域名、不做端口扫描，除非目标明确要求。范围：" + goal
	}
	return "SRC 资产收集", "对授权范围做资产收集：子域名、IP、端口、站点、端点，并登记到资产图。范围：" + goal
}

func hasURLScope(goal string) bool {
	g := strings.ToLower(goal)
	return strings.Contains(g, "http://") || strings.Contains(g, "https://")
}

// wantsFullAssetCollection reports whether the goal explicitly asks for
// subdomain/IP/port collection. Negated forms ("不要子域名", "不做端口扫描")
// are stripped first so a URL-focused goal is not misread.
func wantsFullAssetCollection(goal string) bool {
	g := strings.ToLower(goal)
	for _, neg := range []string{"不要子域名", "不做子域名", "无需子域名", "不收集子域名", "不扫子域名", "不要端口", "不做端口", "不扫端口"} {
		g = strings.ReplaceAll(g, neg, "")
	}
	for _, kw := range []string{"子域名", "子域", "subdomain", "全资产", "资产收集", "端口扫描", "端口探测"} {
		if strings.Contains(g, kw) {
			return true
		}
	}
	return false
}

// mentionsAssetExpansion reports whether a task description/goal asks for
// subdomain, IP-range or port scanning — the dimensions a URL-scoped campaign
// must not expand into. Each keyword occurrence is judged against its own
// clause: a negation before it ("禁止子域枚举、IP/端口扫描") marks the whole
// enumeration as forbidden, while a contrast ("但要做端口扫描") re-enables it.
func mentionsAssetExpansion(text string) bool {
	g := strings.ToLower(text)
	keywords := []string{"子域名", "子域", "subdomain", "端口扫描", "端口探测", "开放端口", "端口资产", "ip 段", "ip段", "网段扫描", "ip 扫描"}
	negations := []string{"不", "禁止", "严禁", "勿", "无需", "避免", "不得"}
	contrasts := []string{"但", "而是", "改为"}
	clauseDelims := "。；;，,\n"

	for _, kw := range keywords {
		offset := 0
		for {
			pos := strings.Index(g[offset:], kw)
			if pos < 0 {
				break
			}
			abs := offset + pos
			// Clause start: after the last sentence/comma delimiter.
			start := abs
			for start > 0 && !strings.ContainsRune(clauseDelims, rune(g[start-1])) {
				start--
			}
			prefix := g[start:abs]
			// A contrast marker resets the negation scope.
			cut := 0
			for _, c := range contrasts {
				if p := strings.LastIndex(prefix, c); p >= 0 && p+len(c) > cut {
					cut = p + len(c)
				}
			}
			prefix = prefix[cut:]
			negated := false
			for _, n := range negations {
				if strings.Contains(prefix, n) {
					negated = true
					break
				}
			}
			if !negated {
				return true
			}
			offset = abs + len(kw)
		}
	}
	return false
}

var campaignHostPattern = regexp.MustCompile(`(?i)https?://([a-z0-9][a-z0-9.\-]*)`)

// campaignScopeHosts extracts the hostnames explicitly authorized by a campaign
// goal. A URL-scoped campaign may only spawn tasks that stay on these hosts.
func campaignScopeHosts(goal string) map[string]bool {
	hosts := map[string]bool{}
	for _, m := range campaignHostPattern.FindAllStringSubmatch(goal, -1) {
		hosts[strings.ToLower(m[1])] = true
	}
	return hosts
}

// outOfScopeHost returns the first host in text that is not authorized by the
// campaign goal, or "" when every referenced host is in scope.
func outOfScopeHost(goal, text string) string {
	hosts := campaignScopeHosts(goal)
	if len(hosts) == 0 {
		return ""
	}
	for _, m := range campaignHostPattern.FindAllStringSubmatch(text, -1) {
		host := strings.ToLower(m[1])
		if !hosts[host] {
			return host
		}
	}
	return ""
}

func (s *Server) campaignRuntimeFor(campaignID int64) *campaignRuntime {
	s.campaignMu.Lock()
	defer s.campaignMu.Unlock()
	return s.campaignRuntimes[campaignID]
}

// wakeCampaign nudges a campaign commander without blocking the caller.
func (s *Server) wakeCampaign(campaignID int64) {
	rt := s.campaignRuntimeFor(campaignID)
	if rt == nil {
		return
	}
	select {
	case rt.wake <- struct{}{}:
	default:
	}
}

// markCampaignManualWake stamps an explicit human action so the supervisor's
// auto-done check backs off while the human is steering the campaign.
func (s *Server) markCampaignManualWake(campaignID int64) {
	if rt := s.campaignRuntimeFor(campaignID); rt != nil {
		rt.manualWakeUnix.Store(time.Now().Unix())
	}
}

// startCampaignRuntime starts the controller for a running campaign (idempotent).
func (s *Server) startCampaignRuntime(c *db.Campaign) {
	if c == nil || c.Status != db.CampaignRunning {
		return
	}
	s.campaignMu.Lock()
	if s.campaignRuntimes == nil {
		s.campaignRuntimes = map[int64]*campaignRuntime{}
	}
	if _, exists := s.campaignRuntimes[c.ID]; exists {
		s.campaignMu.Unlock()
		s.wakeCampaign(c.ID)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	rt := &campaignRuntime{campaignID: c.ID, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	s.campaignRuntimes[c.ID] = rt
	s.campaignMu.Unlock()
	if _, err := s.m.pg.EnsureCampaignSession(c.ID); err != nil {
		log.Printf("[campaign %d] ensure session: %v", c.ID, err)
	}
	go s.runCampaignLoop(rt, c.HeartbeatSeconds)
	log.Printf("[campaign %d] commander runtime started (heartbeat=%ds)", c.ID, c.HeartbeatSeconds)
}

// stopCampaignRuntime stops the controller without touching task state.
func (s *Server) stopCampaignRuntime(campaignID int64) {
	s.campaignMu.Lock()
	rt := s.campaignRuntimes[campaignID]
	delete(s.campaignRuntimes, campaignID)
	s.campaignMu.Unlock()
	if rt != nil {
		if rt.cancel != nil {
			rt.cancel()
		}
	}
}

// restoreCampaignRuntimes re-arms every running campaign after a process restart.
func (s *Server) restoreCampaignRuntimes() {
	if s.m == nil || s.m.pg == nil {
		return
	}
	campaigns, err := s.m.pg.ListCampaigns(db.CampaignRunning)
	if err != nil {
		log.Printf("[campaign] restore: %v", err)
		return
	}
	for _, c := range campaigns {
		s.startCampaignRuntime(c)
	}
}

func (s *Server) runCampaignLoop(rt *campaignRuntime, heartbeatSeconds int) {
	if heartbeatSeconds <= 0 {
		heartbeatSeconds = 120
	}
	ticker := time.NewTicker(time.Duration(heartbeatSeconds) * time.Second)
	defer ticker.Stop()
	supervise := time.NewTicker(15 * time.Second)
	defer supervise.Stop()
	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-rt.wake:
			s.commanderWake(rt.ctx, rt.campaignID)
		case <-ticker.C:
			s.commanderWake(rt.ctx, rt.campaignID)
		case <-supervise.C:
			s.superviseCampaign(rt.ctx, rt.campaignID)
		}
	}
}

// superviseCampaign is the zero-strategy watchdog: deadline, budget, stalls and
// completion. It never decides what to attack.
func (s *Server) superviseCampaign(ctx context.Context, campaignID int64) {
	if ctx.Err() != nil {
		return
	}
	c, err := s.m.pg.GetCampaign(campaignID)
	if err != nil || c == nil || c.Status != db.CampaignRunning {
		return
	}
	now := time.Now()
	// Deadline.
	if c.DeadlineAt > 0 {
		left := time.Until(time.Unix(c.DeadlineAt, 0))
		if left <= 0 {
			_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "error", "deadline", "战役已到截止时间，停止派单并暂停任务")
			s.cascadePauseCampaignTasks(c)
			_, _ = s.m.pg.SetCampaignStatus(c.ID, db.CampaignTimeout)
			s.stopCampaignRuntime(c.ID)
			return
		}
		if left <= 10*time.Minute {
			if ok, _ := s.m.pg.HasRecentCampaignAlert(c.ID, 0, "deadline_10", now.Add(-24*time.Hour)); !ok {
				_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "warn", "deadline_10", "距战役截止不足 10 分钟，进入收尾")
			}
		} else if left <= 30*time.Minute {
			if ok, _ := s.m.pg.HasRecentCampaignAlert(c.ID, 0, "deadline_30", now.Add(-24*time.Hour)); !ok {
				_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "info", "deadline_30", "距战役截止不足 30 分钟")
			}
		}
	}
	// Budget.
	if total, err := s.m.pg.SyncCampaignTokenUsage(c.ID); err == nil {
		c.TokenUsed = total
	}
	if c.TokenBudget > 0 && c.TokenUsed >= c.TokenBudget {
		s.stopCampaignForBudget(c)
		return
	}
	// Stalled tasks: alert only; the commander decides what to do.
	board, err := s.m.pg.GetCampaignBoard(c.ID)
	if err != nil || board == nil {
		return
	}
	stallAfter := 15 * time.Minute
	allDone := len(board.Tasks) > 0
	for _, t := range board.Tasks {
		if !db.IsTerminal(t.Status) && !t.Parked {
			allDone = false
		}
		if t.Parked || t.Paused || db.IsTerminal(t.Status) {
			continue
		}
		last := t.LastActivityAt
		if last <= 0 {
			last = c.CreatedAt
		}
		if now.Sub(time.Unix(last, 0)) < stallAfter {
			continue
		}
		if ok, _ := s.m.pg.HasRecentCampaignAlert(c.ID, t.TaskID, "task_stalled", now.Add(-30*time.Minute)); ok {
			continue
		}
		_, _ = s.m.pg.AddCampaignAlert(c.ID, t.TaskID, "warn", "task_stalled",
			fmt.Sprintf("任务 #%d (%s) 已超过 %s 无新活动", t.TaskID, t.ExternalCode, stallAfter))
	}
	if allDone {
		if rt := s.campaignRuntimeFor(c.ID); rt != nil {
			if last := rt.manualWakeUnix.Load(); last > 0 && now.Sub(time.Unix(last, 0)) < 5*time.Minute {
				return
			}
		}
		var findings, critical, high, medium, low int
		var tokens int64
		for _, t := range board.Tasks {
			findings += t.Findings
			critical += t.Critical
			high += t.High
			medium += t.Medium
			low += t.Low
			tokens += t.Tokens
		}
		body := fmt.Sprintf("战役 #%d 自动完成：所有任务已结束或被搁置。\n资产：scope=%d linked=%d tested=%d untested=%d\n任务：%d 个\n漏洞：total=%d (critical=%d high=%d medium=%d low=%d)\nToken：%d\n后续：发送人类指令会自动重新激活战役；恢复任务前先确认授权范围与测试红线。",
			c.ID, board.Assets.ScopeTotal, board.Assets.LinkedAssets, board.Assets.TestedAssets, board.Assets.Untested,
			len(board.Tasks), findings, critical, high, medium, low, tokens)
		_, _ = s.m.pg.CreateHandover(db.HandoverInput{
			CampaignID: c.ID, Scope: "campaign", Title: "战役自动完成交接",
			Body: body, CreatedBy: "supervisor",
		})
		_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "info", "campaign_done", "所有任务已结束或被搁置，战役自动完成（可发送人类指令重新激活）")
		_, _ = s.m.pg.SetCampaignStatus(c.ID, db.CampaignDone)
		s.stopCampaignRuntime(c.ID)
	}
}

func (s *Server) stopCampaignForBudget(c *db.Campaign) {
	if c == nil {
		return
	}
	_, _ = s.m.pg.AddCampaignAlert(c.ID, 0, "error", "budget_exhausted",
		fmt.Sprintf("token 预算已用尽（%d/%d），暂停战役", c.TokenUsed, c.TokenBudget))
	s.cascadePauseCampaignTasks(c)
	_, _ = s.m.pg.SetCampaignStatus(c.ID, db.CampaignPaused)
	s.stopCampaignRuntime(c.ID)
}

// --- HTTP API ---------------------------------------------------------------

func (s *Server) registerCampaignRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/campaigns", s.listCampaigns)
	mux.HandleFunc("POST /api/campaigns", s.createCampaign)
	mux.HandleFunc("GET /api/campaigns/{id}", s.getCampaign)
	mux.HandleFunc("PATCH /api/campaigns/{id}", s.patchCampaign)
	mux.HandleFunc("DELETE /api/campaigns/{id}", s.deleteCampaign)

	mux.HandleFunc("POST /api/campaigns/{id}/start", s.startCampaign)
	mux.HandleFunc("POST /api/campaigns/{id}/pause", s.pauseCampaign)
	mux.HandleFunc("POST /api/campaigns/{id}/resume", s.resumeCampaign)
	mux.HandleFunc("POST /api/campaigns/{id}/stop", s.stopCampaign)

	mux.HandleFunc("GET /api/campaigns/{id}/board", s.getCampaignBoard)
	mux.HandleFunc("GET /api/campaigns/{id}/board/text", s.getCampaignBoardText)

	mux.HandleFunc("GET /api/campaigns/{id}/tasks", s.listCampaignTasks)
	mux.HandleFunc("POST /api/campaigns/{id}/tasks", s.attachCampaignTask)
	mux.HandleFunc("PATCH /api/campaigns/{id}/tasks/{tid}", s.updateCampaignTask)
	mux.HandleFunc("DELETE /api/campaigns/{id}/tasks/{tid}", s.detachCampaignTask)

	mux.HandleFunc("GET /api/campaigns/{id}/handovers", s.listCampaignHandovers)
	mux.HandleFunc("GET /api/campaigns/{id}/handovers/{hid}", s.getCampaignHandover)
	mux.HandleFunc("GET /api/campaigns/{id}/intel", s.listCampaignIntel)
	mux.HandleFunc("POST /api/campaigns/{id}/intel", s.addCampaignIntel)
	mux.HandleFunc("GET /api/campaigns/{id}/decisions", s.listCampaignDecisions)
	mux.HandleFunc("GET /api/campaigns/{id}/alerts", s.listCampaignAlerts)
	mux.HandleFunc("POST /api/campaigns/{id}/alerts/{aid}/ack", s.ackCampaignAlert)

	mux.HandleFunc("GET /api/campaigns/{id}/budget", s.getCampaignBudget)
	mux.HandleFunc("PUT /api/campaigns/{id}/budget", s.putCampaignBudget)

	mux.HandleFunc("POST /api/campaigns/{id}/commander/wake", s.wakeCampaignHandler)
	mux.HandleFunc("POST /api/campaigns/{id}/commander/chat", s.campaignCommanderChat)
}

func campaignID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) campaignOr404(w http.ResponseWriter, r *http.Request) *db.Campaign {
	id, ok := campaignID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad campaign id")
		return nil
	}
	c, err := s.m.pg.GetCampaign(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil
	}
	if c == nil {
		writeErr(w, http.StatusNotFound, "campaign not found")
		return nil
	}
	return c
}

type campaignCreateReq struct {
	Name               string          `json:"name"`
	Description        string          `json:"description"`
	Goal               string          `json:"goal"`
	CommanderProfileID *int64          `json:"commander_profile_id,omitempty"`
	DefaultWorkerPools json.RawMessage `json:"default_worker_pools,omitempty"`
	MaxParallelTasks   int             `json:"max_parallel_tasks"`
	MaxActionsPerWake  int             `json:"max_actions_per_wake"`
	MaxSpawnsPerHour   int             `json:"max_spawns_per_hour"`
	HeartbeatSeconds   int             `json:"heartbeat_seconds"`
	TokenBudget        int64           `json:"token_budget"`
	DeadlineAt         int64           `json:"deadline_at,omitempty"` // unix seconds
}

func (s *Server) listCampaigns(w http.ResponseWriter, r *http.Request) {
	list, err := s.m.pg.ListCampaigns(strings.TrimSpace(r.URL.Query().Get("status")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createCampaign(w http.ResponseWriter, r *http.Request) {
	var req campaignCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Goal) == "" {
		writeErr(w, http.StatusBadRequest, "goal 不能为空")
		return
	}
	var deadline *time.Time
	if req.DeadlineAt > 0 {
		t := time.Unix(req.DeadlineAt, 0)
		deadline = &t
	}
	c, err := s.m.pg.CreateCampaign(db.CampaignInput{
		Name: req.Name, Description: req.Description, Goal: req.Goal,
		CommanderAgentKey: "commander", CommanderProfileID: req.CommanderProfileID,
		DefaultWorkerPools: req.DefaultWorkerPools,
		MaxParallelTasks: req.MaxParallelTasks, MaxActionsPerWake: req.MaxActionsPerWake,
		MaxSpawnsPerHour: req.MaxSpawnsPerHour, HeartbeatSeconds: req.HeartbeatSeconds,
		TokenBudget: req.TokenBudget, DeadlineAt: deadline,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) getCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	writeJSON(w, http.StatusOK, c)
}

type campaignPatchReq struct {
	Name               *string         `json:"name"`
	Description        *string         `json:"description"`
	Goal               *string         `json:"goal"`
	CommanderProfileID *int64          `json:"commander_profile_id"`
	DefaultWorkerPools json.RawMessage `json:"default_worker_pools"`
	MaxParallelTasks   *int            `json:"max_parallel_tasks"`
	MaxActionsPerWake  *int            `json:"max_actions_per_wake"`
	MaxSpawnsPerHour   *int            `json:"max_spawns_per_hour"`
	HeartbeatSeconds   *int            `json:"heartbeat_seconds"`
	TokenBudget        *int64          `json:"token_budget"`
	DeadlineAt         *int64          `json:"deadline_at"`
}

func (s *Server) patchCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	var req campaignPatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	var deadline *time.Time
	if req.DeadlineAt != nil {
		if *req.DeadlineAt > 0 {
			t := time.Unix(*req.DeadlineAt, 0)
			deadline = &t
		} else {
			zero := time.Unix(0, 0)
			deadline = &zero
		}
	}
	updated, err := s.m.pg.UpdateCampaign(c.ID, db.CampaignPatch{
		Name: req.Name, Description: req.Description, Goal: req.Goal,
		CommanderProfileID: req.CommanderProfileID, DefaultWorkerPools: req.DefaultWorkerPools,
		MaxParallelTasks: req.MaxParallelTasks, MaxActionsPerWake: req.MaxActionsPerWake,
		MaxSpawnsPerHour: req.MaxSpawnsPerHour, HeartbeatSeconds: req.HeartbeatSeconds,
		TokenBudget: req.TokenBudget, DeadlineAt: deadline,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	s.stopCampaignRuntime(c.ID)
	if err := s.m.pg.SoftDeleteCampaign(c.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) startCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	if c.Status == db.CampaignRunning {
		writeJSON(w, http.StatusOK, c)
		return
	}
	tasks, err := s.m.pg.ListCampaignTasks(c.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(tasks) == 0 {
		// SRC bootstrap: a campaign with no tasks starts with an asset task, so
		// "start" is immediately useful instead of an empty shell. A URL-scoped
		// goal stays focused on the given site; only an explicit asset-collection
		// request enables the full subdomain/IP/port template.
		desc, goal := campaignBootstrapGoal(c.Goal)
		t, err := s.m.CreateTaskWithOptions(desc, goal, db.TaskCreateOptions{CampaignID: c.ID})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if tid, err := strconv.ParseInt(t.ID, 10, 64); err == nil {
			_, _ = s.m.pg.AttachCampaignTask(c.ID, tid, "asset-01", 100, "auto bootstrap")
		}
		s.launchTask(t, desc+" "+goal, false)
	}
	updated, err := s.m.pg.SetCampaignStatus(c.ID, db.CampaignRunning)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.startCampaignRuntime(updated)
	s.markCampaignManualWake(updated.ID)
	writeJSON(w, http.StatusOK, updated)
}

// cascadePauseCampaignTasks pauses every non-terminal task the campaign owns.
// It records paused_by_campaign so a later campaign resume only revives those.
func (s *Server) cascadePauseCampaignTasks(c *db.Campaign) {
	if c == nil || s.engine == nil {
		return
	}
	tasks, _ := s.m.pg.ListCampaignTasks(c.ID)
	for _, ct := range tasks {
		if ct.TaskPaused || db.IsTerminal(ct.TaskStatus) {
			continue
		}
		t, ok := s.m.Task(strconv.FormatInt(ct.TaskID, 10))
		if !ok {
			continue
		}
		if _, err := s.applyTaskControl(t, "pause"); err != nil {
			log.Printf("[campaign %d] pause task %d: %v", c.ID, ct.TaskID, err)
			continue
		}
		_ = s.m.pg.SetCampaignTaskPauseFlag(c.ID, ct.TaskID, true)
	}
}

func (s *Server) pauseCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	s.stopCampaignRuntime(c.ID)
	s.cascadePauseCampaignTasks(c)
	updated, err := s.m.pg.SetCampaignStatus(c.ID, db.CampaignPaused)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) resumeCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	tasks, _ := s.m.pg.ListCampaignTasks(c.ID)
	for _, ct := range tasks {
		if !ct.PausedByCampaign {
			continue
		}
		t, ok := s.m.Task(strconv.FormatInt(ct.TaskID, 10))
		if !ok {
			continue
		}
		if _, err := s.applyTaskControl(t, "resume"); err != nil {
			log.Printf("[campaign %d] resume task %d: %v", c.ID, ct.TaskID, err)
			continue
		}
		_ = s.m.pg.SetCampaignTaskPauseFlag(c.ID, ct.TaskID, false)
	}
	updated, err := s.m.pg.SetCampaignStatus(c.ID, db.CampaignRunning)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.startCampaignRuntime(updated)
	s.markCampaignManualWake(updated.ID)
	writeJSON(w, http.StatusOK, updated)
}

// reopenCampaignForHuman revives a non-running campaign when a human explicitly
// instructs the commander. Commander actions only execute while a campaign is
// running, so without this a chat note is recorded but no task is ever started.
// A paused campaign also revives the tasks that the campaign cascade paused.
func (s *Server) reopenCampaignForHuman(c *db.Campaign) (*db.Campaign, bool) {
	if c == nil || c.Status == db.CampaignRunning {
		return c, false
	}
	if c.Status == db.CampaignPaused {
		tasks, _ := s.m.pg.ListCampaignTasks(c.ID)
		for _, ct := range tasks {
			if !ct.PausedByCampaign {
				continue
			}
			t, ok := s.m.Task(strconv.FormatInt(ct.TaskID, 10))
			if !ok {
				continue
			}
			if _, err := s.applyTaskControl(t, "resume"); err != nil {
				log.Printf("[campaign %d] reopen resume task %d: %v", c.ID, ct.TaskID, err)
				continue
			}
			_ = s.m.pg.SetCampaignTaskPauseFlag(c.ID, ct.TaskID, false)
		}
	}
	updated, err := s.m.pg.SetCampaignStatus(c.ID, db.CampaignRunning)
	if err != nil || updated == nil {
		log.Printf("[campaign %d] reopen for human failed: %v", c.ID, err)
		return c, false
	}
	s.startCampaignRuntime(updated)
	return updated, true
}

func (s *Server) stopCampaign(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	s.stopCampaignRuntime(c.ID)
	tasks, _ := s.m.pg.ListCampaignTasks(c.ID)
	for _, ct := range tasks {
		if ct.TaskPaused || db.IsTerminal(ct.TaskStatus) {
			continue
		}
		t, ok := s.m.Task(strconv.FormatInt(ct.TaskID, 10))
		if !ok {
			continue
		}
		if _, err := s.applyTaskControl(t, "pause"); err != nil {
			log.Printf("[campaign %d] stop task %d: %v", c.ID, ct.TaskID, err)
		}
		_ = s.m.pg.SetCampaignTaskPauseFlag(c.ID, ct.TaskID, false)
	}
	updated, err := s.m.pg.SetCampaignStatus(c.ID, db.CampaignStopped)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) getCampaignBoard(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	_, _ = s.m.pg.SyncCampaignTokenUsage(c.ID)
	board, err := s.m.pg.GetCampaignBoard(c.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, board)
}

func (s *Server) getCampaignBoardText(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	board, err := s.m.pg.GetCampaignBoard(c.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(renderCampaignBoardText(board)))
}

func (s *Server) listCampaignTasks(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	list, err := s.m.pg.ListCampaignTasks(c.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type attachCampaignTaskReq struct {
	TaskID       int64  `json:"task_id"`
	ExternalCode string `json:"external_code"`
	Priority     int    `json:"priority"`
	Notes        string `json:"notes"`
}

func (s *Server) attachCampaignTask(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	var req attachCampaignTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	if req.TaskID <= 0 {
		writeErr(w, http.StatusBadRequest, "task_id 不能为空")
		return
	}
	if _, ok := s.m.Task(strconv.FormatInt(req.TaskID, 10)); !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	ct, err := s.m.pg.AttachCampaignTask(c.ID, req.TaskID, req.ExternalCode, req.Priority, req.Notes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.wakeCampaign(c.ID)
	writeJSON(w, http.StatusCreated, ct)
}

type updateCampaignTaskReq struct {
	ExternalCode *string `json:"external_code"`
	Priority     *int    `json:"priority"`
	Parked       *bool   `json:"parked"`
	ParkedReason *string `json:"parked_reason"`
	Notes        *string `json:"notes"`
}

func (s *Server) updateCampaignTask(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	tid, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("tid")), 10, 64)
	if err != nil || tid <= 0 {
		writeErr(w, http.StatusBadRequest, "bad task id")
		return
	}
	var req updateCampaignTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	ct, err := s.m.pg.UpdateCampaignTask(c.ID, tid, req.ExternalCode, req.Priority, req.Parked, req.ParkedReason, req.Notes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ct)
}

func (s *Server) detachCampaignTask(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	tid, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("tid")), 10, 64)
	if err != nil || tid <= 0 {
		writeErr(w, http.StatusBadRequest, "bad task id")
		return
	}
	if err := s.m.pg.DetachCampaignTask(c.ID, tid); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listCampaignHandovers(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	list, err := s.m.pg.ListHandovers(c.ID, 100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getCampaignHandover(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	hid, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("hid")), 10, 64)
	if err != nil || hid <= 0 {
		writeErr(w, http.StatusBadRequest, "bad handover id")
		return
	}
	h, err := s.m.pg.GetHandover(hid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h == nil || h.CampaignID == nil || *h.CampaignID != c.ID {
		writeErr(w, http.StatusNotFound, "handover not found")
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) listCampaignIntel(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	include := r.URL.Query().Get("include_consumed") == "1"
	list, err := s.m.pg.ListCampaignIntel(c.ID, include, 100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type addCampaignIntelReq struct {
	SourceTaskID int64  `json:"source_task_id"`
	TargetTaskID int64  `json:"target_task_id"`
	Kind         string `json:"kind"`
	Content      string `json:"content"`
}

func (s *Server) addCampaignIntel(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	var req addCampaignIntelReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	it, err := s.m.pg.AddCampaignIntel(c.ID, req.SourceTaskID, req.TargetTaskID, req.Kind, req.Content, "human")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Also land as a hint on the target task so the running planner sees it.
	if req.TargetTaskID > 0 {
		if t, ok := s.m.Task(strconv.FormatInt(req.TargetTaskID, 10)); ok {
			_, _ = t.Store.AddNode(db.KindHint, map[string]any{"text": req.Content}, 0, "active", "campaign-intel", nil)
		}
	}
	s.wakeCampaign(c.ID)
	writeJSON(w, http.StatusCreated, it)
}

func (s *Server) listCampaignDecisions(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	list, err := s.m.pg.ListCampaignDecisions(c.ID, 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) listCampaignAlerts(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	list, err := s.m.pg.ListOpenCampaignAlerts(c.ID, 100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) ackCampaignAlert(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	aid, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("aid")), 10, 64)
	if err != nil || aid <= 0 {
		writeErr(w, http.StatusBadRequest, "bad alert id")
		return
	}
	if err := s.m.pg.AckCampaignAlert(aid); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getCampaignBudget(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	if total, err := s.m.pg.SyncCampaignTokenUsage(c.ID); err == nil {
		c.TokenUsed = total
	}
	pct := float64(0)
	if c.TokenBudget > 0 {
		pct = float64(c.TokenUsed) * 100 / float64(c.TokenBudget)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"budget": c.TokenBudget, "used": c.TokenUsed, "pct": pct,
	})
}

func (s *Server) putCampaignBudget(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	var req struct {
		TokenBudget int64 `json:"token_budget"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	if req.TokenBudget < 0 {
		writeErr(w, http.StatusBadRequest, "token_budget 不能为负数")
		return
	}
	if err := s.m.pg.SetCampaignTokenBudget(c.ID, req.TokenBudget); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token_budget": req.TokenBudget})
}

func (s *Server) wakeCampaignHandler(w http.ResponseWriter, r *http.Request) {
	c := s.campaignOr404(w, r)
	if c == nil {
		return
	}
	updated, reopened := s.reopenCampaignForHuman(c)
	s.markCampaignManualWake(updated.ID)
	s.wakeCampaign(updated.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reopened": reopened})
}

// renderCampaignBoardText renders a compact war board for the commander prompt.
func renderCampaignBoardText(b *db.CampaignBoard) string {
	if b == nil || b.Campaign == nil {
		return "(no campaign board)"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "CAMPAIGN #%d %s [%s] goal=%s\n", b.Campaign.ID, b.Campaign.Name, b.Campaign.Status, b.Campaign.Goal)
	if b.Campaign.DeadlineAt > 0 {
		left := time.Until(time.Unix(b.Campaign.DeadlineAt, 0)).Round(time.Minute)
		fmt.Fprintf(&sb, "deadline: %s left\n", left)
	}
	if b.Campaign.TokenBudget > 0 {
		fmt.Fprintf(&sb, "budget: %d/%d (%.1f%%)\n", b.Campaign.TokenUsed, b.Campaign.TokenBudget,
			float64(b.Campaign.TokenUsed)*100/float64(b.Campaign.TokenBudget))
	} else {
		fmt.Fprintf(&sb, "budget: used=%d (unlimited)\n", b.Campaign.TokenUsed)
	}
	fmt.Fprintf(&sb, "assets: scope=%d linked=%d tested=%d untested=%d\n",
		b.Assets.ScopeTotal, b.Assets.LinkedAssets, b.Assets.TestedAssets, b.Assets.Untested)
	sb.WriteString("TASKS:\n")
	maxTasks := 20
	for i, t := range b.Tasks {
		if i >= maxTasks {
			fmt.Fprintf(&sb, "- ... 还有 %d 个任务未列出\n", len(b.Tasks)-maxTasks)
			break
		}
		fmt.Fprintf(&sb, "- #%d [%s] %s status=%s paused=%v parked=%v intents(open=%d run=%d done=%d) facts=%d findings=%d(c%d h%d m%d l%d) idle=%s tokens=%d assets=%d\n",
			t.TaskID, t.ExternalCode, t.TaskName, t.Status, t.Paused, t.Parked,
			t.OpenIntents, t.RunningIntents, t.IntentsDone, t.Facts, t.Findings,
			t.Critical, t.High, t.Medium, t.Low, idleLabel(t.LastActivityAt), t.Tokens, t.AssetsAnchored)
	}
	if len(b.Alerts) > 0 {
		sb.WriteString("ALERTS:\n")
		for i, a := range b.Alerts {
			if i >= 8 {
				fmt.Fprintf(&sb, "- ... 还有 %d 条告警\n", len(b.Alerts)-8)
				break
			}
			fmt.Fprintf(&sb, "- [%s] %s\n", a.Level, a.Message)
		}
	}
	if len(b.Intel) > 0 {
		sb.WriteString("INTEL:\n")
		for i, it := range b.Intel {
			if i >= 10 {
				fmt.Fprintf(&sb, "- ... 还有 %d 条情报\n", len(b.Intel)-10)
				break
			}
			fmt.Fprintf(&sb, "- #%d [%s] %s\n", it.ID, it.Kind, truncateRunes(it.Content, 200))
		}
	}
	return sb.String()
}

func idleLabel(last int64) string {
	if last <= 0 {
		return "never"
	}
	d := time.Since(time.Unix(last, 0)).Round(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String()
}

// commanderWake is the controller entry point. The LLM commander implementation
// lives in campaign_commander.go; this guard only validates the campaign state.
func (s *Server) commanderWake(ctx context.Context, campaignID int64) {
	if ctx.Err() != nil {
		return
	}
	c, err := s.m.pg.GetCampaign(campaignID)
	if err != nil || c == nil || c.Status != db.CampaignRunning {
		return
	}
	// Implemented in campaign_commander.go.
	s.runCommanderTurn(ctx, c)
}

// campaignCommanderChat is wired in campaign_commander.go.
var errCampaignCommanderUnavailable = errors.New("campaign commander unavailable")
