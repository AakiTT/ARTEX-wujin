package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Campaign status values. A campaign is the SRC-level unit above tasks: one
// authorization scope + a set of tasks + budget/deadline + a commander.
const (
	CampaignDraft   = "draft"
	CampaignRunning = "running"
	CampaignPaused  = "paused"
	CampaignDone    = "done"
	CampaignFailed  = "failed"
	CampaignTimeout = "timeout"
	CampaignStopped = "stopped"
)

// Campaign is one SRC engagement (scope + tasks + budget).
type Campaign struct {
	ID                 int64           `json:"id"`
	Name               string          `json:"name"`
	Description        string          `json:"description"`
	Goal               string          `json:"goal"`
	Status             string          `json:"status"`
	CommanderAgentKey  string          `json:"commander_agent_key"`
	CommanderProfileID *int64          `json:"commander_profile_id,omitempty"`
	DefaultWorkerPools json.RawMessage `json:"default_worker_pools,omitempty"`
	MaxParallelTasks   int             `json:"max_parallel_tasks"`
	MaxActionsPerWake  int             `json:"max_actions_per_wake"`
	MaxSpawnsPerHour   int             `json:"max_spawns_per_hour"`
	HeartbeatSeconds   int             `json:"heartbeat_seconds"`
	TokenBudget        int64           `json:"token_budget"`
	TokenUsed          int64           `json:"token_used"`
	CommanderTokens    int64           `json:"commander_tokens"`
	DeadlineAt         int64           `json:"deadline_at,omitempty"`
	StartedAt          int64           `json:"started_at,omitempty"`
	CompletedAt        int64           `json:"completed_at,omitempty"`
	CreatedAt          int64           `json:"created_at"`
	UpdatedAt          int64           `json:"updated_at"`
	TaskCount          int             `json:"task_count"`
}

// CampaignInput is the create payload.
type CampaignInput struct {
	Name               string
	Description        string
	Goal               string
	CommanderAgentKey  string
	CommanderProfileID *int64
	DefaultWorkerPools json.RawMessage
	MaxParallelTasks   int
	MaxActionsPerWake  int
	MaxSpawnsPerHour   int
	HeartbeatSeconds   int
	TokenBudget        int64
	DeadlineAt         *time.Time
}

// CampaignPatch is a partial update.
type CampaignPatch struct {
	Name               *string
	Description        *string
	Goal               *string
	CommanderAgentKey  *string
	CommanderProfileID *int64
	DefaultWorkerPools json.RawMessage
	MaxParallelTasks   *int
	MaxActionsPerWake  *int
	MaxSpawnsPerHour   *int
	HeartbeatSeconds   *int
	TokenBudget        *int64
	DeadlineAt         *time.Time
}

// CampaignTask is a task attached to a campaign with SRC lane metadata.
type CampaignTask struct {
	CampaignID   int64  `json:"campaign_id"`
	TaskID       int64  `json:"task_id"`
	ExternalCode string `json:"external_code"`
	AgentKey     string `json:"agent_key"`
	Priority     int    `json:"priority"`
	Parked       bool   `json:"parked"`
	ParkedReason string `json:"parked_reason"`
	PausedByCampaign bool `json:"paused_by_campaign"`
	Notes        string `json:"notes"`
	TaskName     string `json:"task_name,omitempty"`
	TaskGoal     string `json:"task_goal,omitempty"`
	TaskStatus   string `json:"task_status,omitempty"`
	TaskPaused   bool   `json:"task_paused,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

// HandoverDoc is the successor-facing handover note (campaign/task/worker).
type HandoverDoc struct {
	ID           int64  `json:"id"`
	CampaignID   *int64 `json:"campaign_id,omitempty"`
	TaskID       *int64 `json:"task_id,omitempty"`
	Scope        string `json:"scope"`
	Slot         string `json:"slot"`
	Version      int    `json:"version"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	CreatedBy    string `json:"created_by"`
	SupersededBy *int64 `json:"superseded_by,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// HandoverInput is the create payload.
type HandoverInput struct {
	CampaignID int64
	TaskID     int64
	Scope      string
	Slot       string
	Title      string
	Body       string
	CreatedBy  string
}

// CampaignIntel is a cross-task SRC intel item.
type CampaignIntel struct {
	ID           int64  `json:"id"`
	CampaignID   int64  `json:"campaign_id"`
	SourceTaskID *int64 `json:"source_task_id,omitempty"`
	TargetTaskID *int64 `json:"target_task_id,omitempty"`
	Kind         string `json:"kind"`
	Content      string `json:"content"`
	ContentHash  string `json:"content_hash"`
	CreatedBy    string `json:"created_by"`
	ConsumedAt   int64  `json:"consumed_at,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// CampaignDecision is one audited commander action.
type CampaignDecision struct {
	ID         int64           `json:"id"`
	CampaignID int64           `json:"campaign_id"`
	Seq        int64           `json:"seq"`
	Action     string          `json:"action"`
	Payload    json.RawMessage `json:"payload"`
	Reason     string          `json:"reason"`
	Result     string          `json:"result"`
	CreatedAt  int64           `json:"created_at"`
}

// CampaignAlert is a supervisor/commander alert.
type CampaignAlert struct {
	ID         int64 `json:"id"`
	CampaignID int64 `json:"campaign_id"`
	TaskID     int64 `json:"task_id,omitempty"`
	Level      string `json:"level"`
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	AckedAt    int64  `json:"acked_at,omitempty"`
	CreatedAt  int64  `json:"created_at"`
}

const campaignCols = `id, name, description, goal, status, commander_agent_key, commander_profile_id,
COALESCE(default_worker_pools,'[]'::jsonb), max_parallel_tasks, max_actions_per_wake, max_spawns_per_hour,
heartbeat_seconds, token_budget, token_used, commander_tokens,
COALESCE(EXTRACT(EPOCH FROM deadline_at)::bigint,0),
COALESCE(EXTRACT(EPOCH FROM started_at)::bigint,0),
COALESCE(EXTRACT(EPOCH FROM completed_at)::bigint,0),
EXTRACT(EPOCH FROM created_at)::bigint, EXTRACT(EPOCH FROM updated_at)::bigint,
(SELECT count(*) FROM campaign_tasks ct WHERE ct.campaign_id=campaigns.id)`

func scanCampaign(sc interface{ Scan(...any) error }) (*Campaign, error) {
	var c Campaign
	var pools []byte
	if err := sc.Scan(&c.ID, &c.Name, &c.Description, &c.Goal, &c.Status, &c.CommanderAgentKey,
		&c.CommanderProfileID, &pools, &c.MaxParallelTasks, &c.MaxActionsPerWake, &c.MaxSpawnsPerHour,
		&c.HeartbeatSeconds, &c.TokenBudget, &c.TokenUsed, &c.CommanderTokens, &c.DeadlineAt, &c.StartedAt, &c.CompletedAt,
		&c.CreatedAt, &c.UpdatedAt, &c.TaskCount); err != nil {
		return nil, err
	}
	c.DefaultWorkerPools = json.RawMessage(pools)
	return &c, nil
}

// CreateCampaign inserts a campaign and returns the stored row.
func (d *DB) CreateCampaign(in CampaignInput) (*Campaign, error) {
	in.Goal = strings.TrimSpace(in.Goal)
	if in.Goal == "" {
		return nil, errors.New("campaign goal cannot be empty")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = "SRC 战役"
	}
	if strings.TrimSpace(in.CommanderAgentKey) == "" {
		in.CommanderAgentKey = "commander"
	}
	if in.MaxParallelTasks <= 0 {
		in.MaxParallelTasks = 3
	}
	if in.MaxActionsPerWake <= 0 {
		in.MaxActionsPerWake = 6
	}
	if in.MaxSpawnsPerHour <= 0 {
		in.MaxSpawnsPerHour = 12
	}
	if in.HeartbeatSeconds <= 0 {
		in.HeartbeatSeconds = 120
	}
	pools := in.DefaultWorkerPools
	if len(pools) == 0 {
		pools = json.RawMessage("[]")
	}
	var deadline any
	if in.DeadlineAt != nil {
		deadline = *in.DeadlineAt
	}
	var id int64
	err := d.QueryRow(`
INSERT INTO campaigns(name, description, goal, commander_agent_key, commander_profile_id,
  default_worker_pools, max_parallel_tasks, max_actions_per_wake, max_spawns_per_hour,
  heartbeat_seconds, token_budget, deadline_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
RETURNING id`,
		in.Name, in.Description, in.Goal, in.CommanderAgentKey, in.CommanderProfileID,
		string(jsonbClean(pools)), in.MaxParallelTasks, in.MaxActionsPerWake, in.MaxSpawnsPerHour,
		in.HeartbeatSeconds, in.TokenBudget, deadline).Scan(&id)
	if err != nil {
		return nil, err
	}
	return d.GetCampaign(id)
}

// GetCampaign returns an alive campaign (nil when not found/deleted).
func (d *DB) GetCampaign(id int64) (*Campaign, error) {
	c, err := scanCampaign(d.QueryRow(`SELECT `+campaignCols+` FROM campaigns WHERE id=$1 AND deleted_at IS NULL`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

// ListCampaigns returns alive campaigns, optionally filtered by status.
func (d *DB) ListCampaigns(status string) ([]*Campaign, error) {
	query := `SELECT ` + campaignCols + ` FROM campaigns WHERE deleted_at IS NULL`
	args := []any{}
	if strings.TrimSpace(status) != "" {
		query += ` AND status=$1`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Campaign, 0)
	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateCampaign applies a partial update.
func (d *DB) UpdateCampaign(id int64, p CampaignPatch) (*Campaign, error) {
	var deadline any
	if p.DeadlineAt != nil {
		deadline = *p.DeadlineAt
	}
	var pools any
	if len(p.DefaultWorkerPools) > 0 {
		pools = string(jsonbClean(p.DefaultWorkerPools))
	}
	c, err := scanCampaign(d.QueryRow(`
UPDATE campaigns SET
  name = COALESCE($2, name),
  description = COALESCE($3, description),
  goal = COALESCE($4, goal),
  commander_agent_key = COALESCE($5, commander_agent_key),
  commander_profile_id = COALESCE($6, commander_profile_id),
  default_worker_pools = COALESCE($7::jsonb, default_worker_pools),
  max_parallel_tasks = COALESCE($8, max_parallel_tasks),
  max_actions_per_wake = COALESCE($9, max_actions_per_wake),
  max_spawns_per_hour = COALESCE($10, max_spawns_per_hour),
  heartbeat_seconds = COALESCE($11, heartbeat_seconds),
  token_budget = COALESCE($12, token_budget),
  deadline_at = COALESCE($13, deadline_at)
WHERE id=$1 AND deleted_at IS NULL
RETURNING `+campaignCols,
		id, p.Name, p.Description, p.Goal, p.CommanderAgentKey, p.CommanderProfileID, pools,
		p.MaxParallelTasks, p.MaxActionsPerWake, p.MaxSpawnsPerHour, p.HeartbeatSeconds, p.TokenBudget, deadline))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

// SetCampaignStatus transitions a campaign and stamps started/completed times.
func (d *DB) SetCampaignStatus(id int64, status string) (*Campaign, error) {
	c, err := scanCampaign(d.QueryRow(`
UPDATE campaigns SET
  status=$2,
  started_at = CASE WHEN $2='running' AND started_at IS NULL THEN now() ELSE started_at END,
  completed_at = CASE WHEN $2 IN ('done','failed','timeout','stopped') THEN now() ELSE completed_at END
WHERE id=$1 AND deleted_at IS NULL
RETURNING `+campaignCols, id, status))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

// SoftDeleteCampaign detaches tasks and hides the campaign.
func (d *DB) SoftDeleteCampaign(id int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tasks SET campaign_id=NULL WHERE campaign_id=$1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE campaigns SET deleted_at=now(), status='stopped' WHERE id=$1 AND deleted_at IS NULL`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// AttachCampaignTask links an existing task to a campaign.
func (d *DB) AttachCampaignTask(campaignID, taskID int64, externalCode string, priority int, notes string) (*CampaignTask, error) {
	return d.AttachCampaignTaskWithAgent(campaignID, taskID, "", externalCode, priority, notes)
}

// AttachCampaignTaskWithAgent links a task and records its squad identity.
func (d *DB) AttachCampaignTaskWithAgent(campaignID, taskID int64, agentKey, externalCode string, priority int, notes string) (*CampaignTask, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRow(`SELECT true FROM campaigns WHERE id=$1 AND deleted_at IS NULL`, campaignID).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return nil, errors.New("campaign not found")
		}
		return nil, err
	}
	var current sql.NullInt64
	if err := tx.QueryRow(`SELECT campaign_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&current); err != nil {
		if err == sql.ErrNoRows {
			return nil, errors.New("task not found")
		}
		return nil, err
	}
	if current.Valid && current.Int64 != 0 && current.Int64 != campaignID {
		return nil, errors.New("task already belongs to another campaign")
	}
	if _, err := tx.Exec(`UPDATE tasks SET campaign_id=$1 WHERE id=$2`, campaignID, taskID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`
INSERT INTO campaign_tasks(campaign_id, task_id, external_code, agent_key, priority, notes)
VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (campaign_id, task_id) DO UPDATE
SET external_code=EXCLUDED.external_code,
    agent_key=EXCLUDED.agent_key,
    priority=EXCLUDED.priority,
    notes=EXCLUDED.notes`, campaignID, taskID, strings.TrimSpace(externalCode), strings.TrimSpace(agentKey), priority, notes); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetCampaignTask(campaignID, taskID)
}

// DetachCampaignTask unlinks a task.
func (d *DB) DetachCampaignTask(campaignID, taskID int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tasks SET campaign_id=NULL WHERE id=$1 AND campaign_id=$2`, taskID, campaignID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM campaign_tasks WHERE campaign_id=$1 AND task_id=$2`, campaignID, taskID); err != nil {
		return err
	}
	return tx.Commit()
}

const campaignTaskCols = `ct.campaign_id, ct.task_id, ct.external_code, COALESCE(ct.agent_key,''), ct.priority, ct.parked,
COALESCE(ct.parked_reason,''), COALESCE(ct.paused_by_campaign,false), COALESCE(ct.notes,''),
COALESCE(t.name,''), COALESCE(t.goal,''), COALESCE(t.status,''), COALESCE(t.paused,false),
EXTRACT(EPOCH FROM ct.created_at)::bigint, EXTRACT(EPOCH FROM ct.updated_at)::bigint`

func scanCampaignTask(sc interface{ Scan(...any) error }) (*CampaignTask, error) {
	var c CampaignTask
	if err := sc.Scan(&c.CampaignID, &c.TaskID, &c.ExternalCode, &c.AgentKey, &c.Priority, &c.Parked,
		&c.ParkedReason, &c.PausedByCampaign, &c.Notes, &c.TaskName, &c.TaskGoal, &c.TaskStatus, &c.TaskPaused,
		&c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, nil
}

// GetCampaignTask returns one link.
func (d *DB) GetCampaignTask(campaignID, taskID int64) (*CampaignTask, error) {
	ct, err := scanCampaignTask(d.QueryRow(`
SELECT `+campaignTaskCols+`
FROM campaign_tasks ct JOIN tasks t ON t.id=ct.task_id
WHERE ct.campaign_id=$1 AND ct.task_id=$2`, campaignID, taskID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return ct, err
}

// ListCampaignTasks returns all attached tasks ordered by priority then id.
func (d *DB) ListCampaignTasks(campaignID int64) ([]*CampaignTask, error) {
	rows, err := d.Query(`
SELECT `+campaignTaskCols+`
FROM campaign_tasks ct JOIN tasks t ON t.id=ct.task_id
WHERE ct.campaign_id=$1
ORDER BY ct.priority DESC, ct.task_id ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*CampaignTask, 0)
	for rows.Next() {
		ct, err := scanCampaignTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ct)
	}
	return out, rows.Err()
}

// UpdateCampaignTask updates lane metadata.
func (d *DB) UpdateCampaignTask(campaignID, taskID int64, externalCode *string, priority *int, parked *bool, parkedReason, notes *string) (*CampaignTask, error) {
	_, err := d.Exec(`
UPDATE campaign_tasks SET
  external_code = COALESCE($3, external_code),
  priority = COALESCE($4, priority),
  parked = COALESCE($5, parked),
  parked_reason = COALESCE($6, parked_reason),
  notes = COALESCE($7, notes)
WHERE campaign_id=$1 AND task_id=$2`, campaignID, taskID, externalCode, priority, parked, parkedReason, notes)
	if err != nil {
		return nil, err
	}
	return d.GetCampaignTask(campaignID, taskID)
}

// CountRecentCampaignTasks counts tasks attached to a campaign since a cutoff.
func (d *DB) CountRecentCampaignTasks(campaignID int64, since time.Time) (int, error) {
	var n int
	err := d.QueryRow(`SELECT count(*) FROM campaign_tasks WHERE campaign_id=$1 AND created_at >= $2`,
		campaignID, since).Scan(&n)
	return n, err
}

// SetCampaignTaskPauseFlag records whether this campaign paused the task, so a
// campaign resume only revives tasks it actually paused.
func (d *DB) SetCampaignTaskPauseFlag(campaignID, taskID int64, paused bool) error {
	_, err := d.Exec(`UPDATE campaign_tasks SET paused_by_campaign=$3 WHERE campaign_id=$1 AND task_id=$2`,
		campaignID, taskID, paused)
	return err
}

// CreateHandover inserts a new version and marks the previous one superseded.
func (d *DB) CreateHandover(in HandoverInput) (*HandoverDoc, error) {
	if strings.TrimSpace(in.Body) == "" {
		return nil, errors.New("handover body cannot be empty")
	}
	if in.Scope != "campaign" && in.Scope != "task" && in.Scope != "worker" {
		return nil, errors.New("handover scope must be campaign/task/worker")
	}
	var campaignID, taskID any
	if in.CampaignID > 0 {
		campaignID = in.CampaignID
	}
	if in.TaskID > 0 {
		taskID = in.TaskID
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow(`
SELECT COALESCE(MAX(version),0)+1 FROM handover_docs
WHERE COALESCE(campaign_id,0)=COALESCE($1,0)
  AND COALESCE(task_id,0)=COALESCE($2,0)
  AND scope=$3 AND slot=$4`, campaignID, taskID, in.Scope, in.Slot).Scan(&version); err != nil {
		return nil, err
	}
	var id int64
	if err := tx.QueryRow(`
INSERT INTO handover_docs(campaign_id, task_id, scope, slot, version, title, body, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
RETURNING id`, campaignID, taskID, in.Scope, in.Slot, version, in.Title, in.Body, in.CreatedBy).Scan(&id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`
UPDATE handover_docs SET superseded_by=$1
WHERE id = (
  SELECT id FROM handover_docs
  WHERE COALESCE(campaign_id,0)=COALESCE($2,0)
    AND COALESCE(task_id,0)=COALESCE($3,0)
    AND scope=$4 AND slot=$5 AND id<>$1
  ORDER BY version DESC LIMIT 1
)`, id, campaignID, taskID, in.Scope, in.Slot); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHandover(id)
}

// GetHandover returns one document.
func (d *DB) GetHandover(id int64) (*HandoverDoc, error) {
	var h HandoverDoc
	err := d.QueryRow(`
SELECT id, campaign_id, task_id, scope, slot, version, title, body, created_by,
       superseded_by, EXTRACT(EPOCH FROM created_at)::bigint
FROM handover_docs WHERE id=$1`, id).Scan(&h.ID, &h.CampaignID, &h.TaskID, &h.Scope, &h.Slot,
		&h.Version, &h.Title, &h.Body, &h.CreatedBy, &h.SupersededBy, &h.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &h, err
}

// LatestHandover returns the newest handover for a scope (nil when none).
func (d *DB) LatestHandover(campaignID, taskID int64, scope, slot string) (*HandoverDoc, error) {
	var h HandoverDoc
	err := d.QueryRow(`
SELECT id, campaign_id, task_id, scope, slot, version, title, body, created_by,
       superseded_by, EXTRACT(EPOCH FROM created_at)::bigint
FROM handover_docs
WHERE COALESCE(campaign_id,0)=COALESCE($1,0)
  AND COALESCE(task_id,0)=COALESCE($2,0)
  AND scope=$3 AND ($4='' OR slot=$4)
ORDER BY version DESC, id DESC LIMIT 1`, campaignID, taskID, scope, slot).Scan(&h.ID, &h.CampaignID, &h.TaskID,
		&h.Scope, &h.Slot, &h.Version, &h.Title, &h.Body, &h.CreatedBy, &h.SupersededBy, &h.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &h, err
}

// ListHandovers returns recent documents for a campaign.
func (d *DB) ListHandovers(campaignID int64, limit int) ([]*HandoverDoc, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT id, campaign_id, task_id, scope, slot, version, title, body, created_by,
       superseded_by, EXTRACT(EPOCH FROM created_at)::bigint
FROM handover_docs WHERE campaign_id=$1
ORDER BY id DESC LIMIT $2`, campaignID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*HandoverDoc, 0)
	for rows.Next() {
		var h HandoverDoc
		if err := rows.Scan(&h.ID, &h.CampaignID, &h.TaskID, &h.Scope, &h.Slot, &h.Version,
			&h.Title, &h.Body, &h.CreatedBy, &h.SupersededBy, &h.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &h)
	}
	return out, rows.Err()
}

// AddCampaignIntel inserts an intel item, deduplicating identical open content.
func (d *DB) AddCampaignIntel(campaignID, sourceTaskID, targetTaskID int64, kind, content, createdBy string) (*CampaignIntel, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, errors.New("campaign intel content cannot be empty")
	}
	if kind == "" {
		kind = "technique"
	}
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	var source, target any
	if sourceTaskID > 0 {
		source = sourceTaskID
	}
	if targetTaskID > 0 {
		target = targetTaskID
	}
	var id int64
	err := d.QueryRow(`
INSERT INTO campaign_intel(campaign_id, source_task_id, target_task_id, kind, content, content_hash, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT DO NOTHING
RETURNING id`, campaignID, source, target, kind, content, hash, createdBy).Scan(&id)
	if err == sql.ErrNoRows {
		// Already present: return the existing open row.
		return d.findCampaignIntel(campaignID, targetTaskID, hash)
	}
	if err != nil {
		return nil, err
	}
	return d.GetCampaignIntel(id)
}

func (d *DB) findCampaignIntel(campaignID, targetTaskID int64, hash string) (*CampaignIntel, error) {
	var id int64
	err := d.QueryRow(`
SELECT id FROM campaign_intel
WHERE campaign_id=$1 AND COALESCE(target_task_id,0)=$2 AND content_hash=$3 AND consumed_at IS NULL
LIMIT 1`, campaignID, targetTaskID, hash).Scan(&id)
	if err != nil {
		return nil, err
	}
	return d.GetCampaignIntel(id)
}

// GetCampaignIntel returns one item.
func (d *DB) GetCampaignIntel(id int64) (*CampaignIntel, error) {
	var it CampaignIntel
	err := d.QueryRow(`
SELECT id, campaign_id, source_task_id, target_task_id, kind, content, content_hash, created_by,
       COALESCE(EXTRACT(EPOCH FROM consumed_at)::bigint,0), EXTRACT(EPOCH FROM created_at)::bigint
FROM campaign_intel WHERE id=$1`, id).Scan(&it.ID, &it.CampaignID, &it.SourceTaskID, &it.TargetTaskID,
		&it.Kind, &it.Content, &it.ContentHash, &it.CreatedBy, &it.ConsumedAt, &it.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &it, err
}

// ListCampaignIntel returns recent intel (optionally only unconsumed).
func (d *DB) ListCampaignIntel(campaignID int64, includeConsumed bool, limit int) ([]*CampaignIntel, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT id, campaign_id, source_task_id, target_task_id, kind, content, content_hash, created_by,
       COALESCE(EXTRACT(EPOCH FROM consumed_at)::bigint,0), EXTRACT(EPOCH FROM created_at)::bigint
FROM campaign_intel WHERE campaign_id=$1`
	if !includeConsumed {
		q += ` AND consumed_at IS NULL`
	}
	q += ` ORDER BY id DESC LIMIT $2`
	rows, err := d.Query(q, campaignID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*CampaignIntel, 0)
	for rows.Next() {
		var it CampaignIntel
		if err := rows.Scan(&it.ID, &it.CampaignID, &it.SourceTaskID, &it.TargetTaskID, &it.Kind,
			&it.Content, &it.ContentHash, &it.CreatedBy, &it.ConsumedAt, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &it)
	}
	return out, rows.Err()
}

// ConsumeCampaignIntel marks an item consumed.
func (d *DB) ConsumeCampaignIntel(id int64) error {
	_, err := d.Exec(`UPDATE campaign_intel SET consumed_at=now() WHERE id=$1 AND consumed_at IS NULL`, id)
	return err
}

// AppendCampaignDecision writes one audited action with a per-campaign sequence.
func (d *DB) AppendCampaignDecision(campaignID int64, action string, payload json.RawMessage, reason, result string) (*CampaignDecision, error) {
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	var dec CampaignDecision
	err := d.QueryRow(`
INSERT INTO campaign_decisions(campaign_id, seq, action, payload, reason, result)
SELECT $1, COALESCE(MAX(seq),0)+1, $2, $3, $4, $5
FROM campaign_decisions WHERE campaign_id=$1
RETURNING id, campaign_id, seq, action, payload, reason, result, EXTRACT(EPOCH FROM created_at)::bigint`,
		campaignID, action, string(jsonbClean(payload)), reason, result).Scan(&dec.ID, &dec.CampaignID, &dec.Seq,
		&dec.Action, &dec.Payload, &dec.Reason, &dec.Result, &dec.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &dec, nil
}

// ListCampaignDecisions returns recent actions.
func (d *DB) ListCampaignDecisions(campaignID int64, limit int) ([]*CampaignDecision, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.Query(`
SELECT id, campaign_id, seq, action, payload, reason, result, EXTRACT(EPOCH FROM created_at)::bigint
FROM campaign_decisions WHERE campaign_id=$1 ORDER BY id DESC LIMIT $2`, campaignID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*CampaignDecision, 0)
	for rows.Next() {
		var dec CampaignDecision
		var payload []byte
		if err := rows.Scan(&dec.ID, &dec.CampaignID, &dec.Seq, &dec.Action, &payload, &dec.Reason, &dec.Result, &dec.CreatedAt); err != nil {
			return nil, err
		}
		dec.Payload = json.RawMessage(payload)
		out = append(out, &dec)
	}
	return out, rows.Err()
}

// CurrentCampaignSession returns the active segment seq (0 when none).
func (d *DB) CurrentCampaignSession(campaignID int64) (int, error) {
	var seq int
	err := d.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM campaign_sessions WHERE campaign_id=$1`, campaignID).Scan(&seq)
	return seq, err
}

// EnsureCampaignSession creates segment 1 when the campaign has none.
func (d *DB) EnsureCampaignSession(campaignID int64) (int, error) {
	seq, err := d.CurrentCampaignSession(campaignID)
	if err != nil || seq > 0 {
		return seq, err
	}
	_, err = d.Exec(`INSERT INTO campaign_sessions(campaign_id, seq) VALUES ($1,1) ON CONFLICT DO NOTHING`, campaignID)
	return 1, err
}

// RotateCampaignSession ends the current segment and opens the next one.
func (d *DB) RotateCampaignSession(campaignID, handoverID int64) (int, error) {
	cur, err := d.EnsureCampaignSession(campaignID)
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE campaign_sessions SET ended_at=now() WHERE campaign_id=$1 AND seq=$2 AND ended_at IS NULL`, campaignID, cur); err != nil {
		return 0, err
	}
	var hid any
	if handoverID > 0 {
		hid = handoverID
	}
	if _, err := tx.Exec(`INSERT INTO campaign_sessions(campaign_id, seq, handover_id) VALUES ($1,$2,$3)`, campaignID, cur+1, hid); err != nil {
		return 0, err
	}
	return cur + 1, tx.Commit()
}

// AddCampaignAlert records a supervisor alert.
func (d *DB) AddCampaignAlert(campaignID, taskID int64, level, kind, message string) (*CampaignAlert, error) {
	if level != "info" && level != "warn" && level != "error" {
		level = "warn"
	}
	var tid any
	if taskID > 0 {
		tid = taskID
	}
	var a CampaignAlert
	err := d.QueryRow(`
INSERT INTO campaign_alerts(campaign_id, task_id, level, kind, message)
VALUES ($1,$2,$3,$4,$5)
RETURNING id, campaign_id, COALESCE(task_id,0), level, kind, message,
          COALESCE(EXTRACT(EPOCH FROM acked_at)::bigint,0), EXTRACT(EPOCH FROM created_at)::bigint`,
		campaignID, tid, level, kind, message).Scan(&a.ID, &a.CampaignID, &a.TaskID, &a.Level, &a.Kind,
		&a.Message, &a.AckedAt, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ListOpenCampaignAlerts returns unacked alerts.
func (d *DB) ListOpenCampaignAlerts(campaignID int64, limit int) ([]*CampaignAlert, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT id, campaign_id, COALESCE(task_id,0), level, kind, message,
       COALESCE(EXTRACT(EPOCH FROM acked_at)::bigint,0), EXTRACT(EPOCH FROM created_at)::bigint
FROM campaign_alerts WHERE campaign_id=$1 AND acked_at IS NULL
ORDER BY id DESC LIMIT $2`, campaignID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*CampaignAlert, 0)
	for rows.Next() {
		var a CampaignAlert
		if err := rows.Scan(&a.ID, &a.CampaignID, &a.TaskID, &a.Level, &a.Kind, &a.Message, &a.AckedAt, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// AckCampaignAlert marks an alert acknowledged.
func (d *DB) AckCampaignAlert(id int64) error {
	_, err := d.Exec(`UPDATE campaign_alerts SET acked_at=now() WHERE id=$1 AND acked_at IS NULL`, id)
	return err
}

// HasRecentCampaignAlert reports whether a same-kind alert was created recently.
func (d *DB) HasRecentCampaignAlert(campaignID, taskID int64, kind string, since time.Time) (bool, error) {
	var ok bool
	err := d.QueryRow(`SELECT EXISTS(
SELECT 1 FROM campaign_alerts
WHERE campaign_id=$1 AND COALESCE(task_id,0)=$2 AND kind=$3 AND created_at >= $4)`,
		campaignID, taskID, kind, since).Scan(&ok)
	return ok, err
}

// AddCampaignTokenUsage increments the commander-side token counter. Task token
// usage is folded in by SyncCampaignTokenUsage.
func (d *DB) AddCampaignTokenUsage(campaignID, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	_, err := d.Exec(`UPDATE campaigns SET token_used=token_used+$2, commander_tokens=commander_tokens+$2 WHERE id=$1`,
		campaignID, tokens)
	return err
}

// SyncCampaignTokenUsage recomputes token_used = commander_tokens + the sum of
// all token columns across the campaign's task activities. It returns the total.
func (d *DB) SyncCampaignTokenUsage(campaignID int64) (int64, error) {
	var taskTokens, commander int64
	if err := d.QueryRow(`
SELECT COALESCE(SUM(COALESCE(a.input_tokens,0)+COALESCE(a.output_tokens,0)
                 +COALESCE(a.cache_read_tokens,0)+COALESCE(a.cache_write_tokens,0)),0)
FROM activity a
JOIN tasks t ON t.exploration_id=a.exploration_id
JOIN campaign_tasks ct ON ct.task_id=t.id
WHERE ct.campaign_id=$1`, campaignID).Scan(&taskTokens); err != nil {
		return 0, err
	}
	if err := d.QueryRow(`SELECT commander_tokens FROM campaigns WHERE id=$1`, campaignID).Scan(&commander); err != nil {
		return 0, err
	}
	total := commander + taskTokens
	if _, err := d.Exec(`UPDATE campaigns SET token_used=$2 WHERE id=$1`, campaignID, total); err != nil {
		return 0, err
	}
	return total, nil
}

// SetCampaignTokenBudget updates the budget (0 = unlimited).
func (d *DB) SetCampaignTokenBudget(campaignID, budget int64) error {
	_, err := d.Exec(`UPDATE campaigns SET token_budget=$2 WHERE id=$1 AND deleted_at IS NULL`, campaignID, budget)
	return err
}
