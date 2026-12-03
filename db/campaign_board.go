package db

import "time"

// CampaignTaskBoardRow is one task's live posture inside a campaign board.
type CampaignTaskBoardRow struct {
	TaskID          int64  `json:"task_id"`
	ExternalCode    string `json:"external_code"`
	TaskName        string `json:"task_name"`
	TaskGoal        string `json:"task_goal"`
	Status          string `json:"status"`
	Paused          bool   `json:"paused"`
	Queued          bool   `json:"queued"`
	Parked          bool   `json:"parked"`
	OpenIntents     int    `json:"open_intents"`
	RunningIntents  int    `json:"running_intents"`
	Facts           int    `json:"facts"`
	Findings        int    `json:"findings"`
	Critical        int    `json:"critical"`
	High            int    `json:"high"`
	Medium          int    `json:"medium"`
	Low             int    `json:"low"`
	LastActivityAt  int64  `json:"last_activity_at"`
	Tokens          int64  `json:"tokens"`
	WorkerCount     int    `json:"worker_count"`
	IntentsDone     int    `json:"intents_done"`
	AssetsAnchored  int    `json:"assets_anchored"`
}

// CampaignAssetSummary is the SRC asset-coverage slice of the board.
type CampaignAssetSummary struct {
	ScopeTotal   int            `json:"scope_total"`
	LinkedAssets int            `json:"linked_assets"`
	TestedAssets int            `json:"tested_assets"`
	Untested     int            `json:"untested"`
	ByType       map[string]int `json:"by_type"`
}

// CampaignBoard is the compact war-board payload used by the UI and the
// commander prompt. It is deliberately derived (no new state).
type CampaignBoard struct {
	Campaign    *Campaign              `json:"campaign"`
	Tasks       []CampaignTaskBoardRow `json:"tasks"`
	Assets      CampaignAssetSummary   `json:"assets"`
	Alerts      []*CampaignAlert       `json:"alerts"`
	Intel       []*CampaignIntel       `json:"intel"`
	GeneratedAt int64                  `json:"generated_at"`
}

// GetCampaignBoard aggregates the campaign's live posture in a handful of
// indexed queries. It is safe to call on every commander wake-up.
func (d *DB) GetCampaignBoard(campaignID int64) (*CampaignBoard, error) {
	c, err := d.GetCampaign(campaignID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, nil
	}
	board := &CampaignBoard{Campaign: c, GeneratedAt: time.Now().Unix()}

	rows, err := d.Query(`
SELECT t.id,
       COALESCE(ct.external_code,''),
       COALESCE(t.name,''),
       COALESCE(t.goal,''),
       COALESCE(t.status,''),
       COALESCE(t.paused,false),
       COALESCE(t.queued,false),
       COALESCE(ct.parked,false),
       (SELECT count(*) FROM exploration_nodes n
         WHERE n.exploration_id=t.exploration_id AND n.kind='intent' AND n.state='open'),
       (SELECT count(*) FROM exploration_nodes n
         WHERE n.exploration_id=t.exploration_id AND n.kind='intent' AND n.state='running'),
       (SELECT count(*) FROM exploration_nodes n
         WHERE n.exploration_id=t.exploration_id AND n.kind='intent' AND n.state='done'),
       (SELECT count(*) FROM exploration_nodes n
         WHERE n.exploration_id=t.exploration_id AND n.kind='fact' AND n.state IN ('confirmed','origin')),
       (SELECT count(*) FROM findings f WHERE f.task_id=t.id),
       (SELECT count(*) FROM findings f WHERE f.task_id=t.id AND f.severity='critical'),
       (SELECT count(*) FROM findings f WHERE f.task_id=t.id AND f.severity='high'),
       (SELECT count(*) FROM findings f WHERE f.task_id=t.id AND f.severity='medium'),
       (SELECT count(*) FROM findings f WHERE f.task_id=t.id AND f.severity='low'),
       (SELECT COALESCE(EXTRACT(EPOCH FROM MAX(a.created_at))::bigint,0) FROM activity a
         WHERE a.exploration_id=t.exploration_id),
       (SELECT COALESCE(SUM(COALESCE(a.input_tokens,0)+COALESCE(a.output_tokens,0)
                          +COALESCE(a.cache_read_tokens,0)+COALESCE(a.cache_write_tokens,0)),0)
          FROM activity a WHERE a.exploration_id=t.exploration_id),
       COALESCE(t.worker_count,0),
       (SELECT count(DISTINCT aa.asset_id)
          FROM exploration_anchors aa
          JOIN exploration_nodes n ON n.id=aa.node_id
         WHERE n.exploration_id=t.exploration_id)
FROM campaign_tasks ct
JOIN tasks t ON t.id=ct.task_id
WHERE ct.campaign_id=$1 AND t.deleted_at IS NULL
ORDER BY ct.priority DESC, t.id ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	board.Tasks = make([]CampaignTaskBoardRow, 0)
	for rows.Next() {
		var r CampaignTaskBoardRow
		if err := rows.Scan(&r.TaskID, &r.ExternalCode, &r.TaskName, &r.TaskGoal, &r.Status,
			&r.Paused, &r.Queued, &r.Parked, &r.OpenIntents, &r.RunningIntents, &r.IntentsDone,
			&r.Facts, &r.Findings, &r.Critical, &r.High, &r.Medium, &r.Low,
			&r.LastActivityAt, &r.Tokens, &r.WorkerCount, &r.AssetsAnchored); err != nil {
			return nil, err
		}
		board.Tasks = append(board.Tasks, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// SRC scope and asset coverage.
	_ = d.QueryRow(`SELECT count(*) FROM task_scope ts
JOIN campaign_tasks ct ON ct.task_id=ts.task_id WHERE ct.campaign_id=$1`, campaignID).
		Scan(&board.Assets.ScopeTotal)
	_ = d.QueryRow(`SELECT count(DISTINCT l.asset_id)
FROM task_asset_links l
JOIN campaign_tasks ct ON ct.task_id=l.task_id
WHERE ct.campaign_id=$1`, campaignID).Scan(&board.Assets.LinkedAssets)
	_ = d.QueryRow(`
SELECT count(DISTINCT aa.asset_id)
FROM exploration_anchors aa
JOIN exploration_nodes n ON n.id=aa.node_id
JOIN tasks t ON t.exploration_id=n.exploration_id
JOIN campaign_tasks ct ON ct.task_id=t.id
WHERE ct.campaign_id=$1`, campaignID).Scan(&board.Assets.TestedAssets)

	board.Assets.ByType = map[string]int{}
	typeRows, err := d.Query(`
SELECT a.type, count(DISTINCT a.id)
FROM task_asset_links l
JOIN assets a ON a.id=l.asset_id
JOIN campaign_tasks ct ON ct.task_id=l.task_id
WHERE ct.campaign_id=$1
GROUP BY a.type`, campaignID)
	if err == nil {
		defer typeRows.Close()
		for typeRows.Next() {
			var typ string
			var n int
			if err := typeRows.Scan(&typ, &n); err != nil {
				return nil, err
			}
			board.Assets.ByType[typ] = n
		}
	}
	if board.Assets.LinkedAssets > board.Assets.TestedAssets {
		board.Assets.Untested = board.Assets.LinkedAssets - board.Assets.TestedAssets
	}

	board.Alerts, _ = d.ListOpenCampaignAlerts(campaignID, 20)
	board.Intel, _ = d.ListCampaignIntel(campaignID, false, 20)
	return board, nil
}
