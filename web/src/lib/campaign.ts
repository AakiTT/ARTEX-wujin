// SRC campaign ("军团模式") client. Mirrors the Go /api/campaigns payloads.

import { http } from "@/lib/api";

export type CampaignStatus = "draft" | "running" | "paused" | "done" | "failed" | "timeout" | "stopped";

export interface Campaign {
  id: number;
  name: string;
  description: string;
  goal: string;
  status: CampaignStatus;
  commander_agent_key: string;
  commander_profile_id?: number;
  default_worker_pools?: unknown[];
  max_parallel_tasks: number;
  max_actions_per_wake: number;
  max_spawns_per_hour: number;
  heartbeat_seconds: number;
  token_budget: number;
  token_used: number;
  deadline_at?: number;
  started_at?: number;
  completed_at?: number;
  created_at: number;
  updated_at: number;
  task_count: number;
}

export interface CampaignTaskRow {
  campaign_id: number;
  task_id: number;
  external_code: string;
  agent_key: string;
  priority: number;
  parked: boolean;
  parked_reason: string;
  paused_by_campaign: boolean;
  notes: string;
  task_name?: string;
  task_goal?: string;
  task_status?: string;
  task_paused?: boolean;
  created_at: number;
  updated_at: number;
}

export interface CampaignBoardTask {
  task_id: number;
  external_code: string;
  task_name: string;
  task_goal: string;
  status: string;
  paused: boolean;
  queued: boolean;
  parked: boolean;
  open_intents: number;
  running_intents: number;
  facts: number;
  findings: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_activity_at: number;
  tokens: number;
  worker_count: number;
  intents_done: number;
  assets_anchored: number;
}

export interface CampaignAssetSummary {
  scope_total: number;
  linked_assets: number;
  tested_assets: number;
  untested: number;
  by_type: Record<string, number>;
}

export interface CampaignAlert {
  id: number;
  campaign_id: number;
  task_id?: number;
  level: "info" | "warn" | "error";
  kind: string;
  message: string;
  acked_at?: number;
  created_at: number;
}

export interface CampaignIntel {
  id: number;
  campaign_id: number;
  source_task_id?: number;
  target_task_id?: number;
  kind: string;
  content: string;
  created_by: string;
  created_at: number;
}

export interface CampaignBoard {
  campaign: Campaign;
  tasks: CampaignBoardTask[];
  assets: CampaignAssetSummary;
  alerts: CampaignAlert[];
  intel: CampaignIntel[];
  generated_at: number;
}

export interface CampaignDecision {
  id: number;
  campaign_id: number;
  seq: number;
  action: string;
  payload: Record<string, unknown>;
  reason: string;
  result: string;
  created_at: number;
}

export interface HandoverDoc {
  id: number;
  campaign_id?: number;
  task_id?: number;
  scope: string;
  slot: string;
  version: number;
  title: string;
  body: string;
  created_by: string;
  created_at: number;
}

export interface CampaignCreateInput {
  name: string;
  description?: string;
  goal: string;
  default_worker_pools?: Array<{ agent_key: string; profile_id: number; workers: number }>;
  max_parallel_tasks?: number;
  token_budget?: number;
  deadline_at?: number;
}

export interface CommanderChatResult {
  reply?: string;
  actions?: unknown[];
  parsed: boolean;
  error?: string;
}

const base = "/campaigns";

export const campaignApi = {
  list: (status?: string) => http<Campaign[]>(`${base}${status ? `?status=${encodeURIComponent(status)}` : ""}`),
  create: (input: CampaignCreateInput) => http<Campaign>(base, { method: "POST", body: JSON.stringify(input) }),
  get: (id: number) => http<Campaign>(`${base}/${id}`),
  start: (id: number) => http<Campaign>(`${base}/${id}/start`, { method: "POST" }),
  pause: (id: number) => http<Campaign>(`${base}/${id}/pause`, { method: "POST" }),
  resume: (id: number) => http<Campaign>(`${base}/${id}/resume`, { method: "POST" }),
  stop: (id: number) => http<Campaign>(`${base}/${id}/stop`, { method: "POST" }),
  delete: (id: number) => http<void>(`${base}/${id}`, { method: "DELETE" }),
  board: (id: number) => http<CampaignBoard>(`${base}/${id}/board`),
  tasks: (id: number) => http<CampaignTaskRow[]>(`${base}/${id}/tasks`),
  attachTask: (id: number, body: { task_id: number; external_code?: string; priority?: number; notes?: string }) =>
    http<CampaignTaskRow>(`${base}/${id}/tasks`, { method: "POST", body: JSON.stringify(body) }),
  updateTask: (id: number, taskId: number, body: Record<string, unknown>) =>
    http<CampaignTaskRow>(`${base}/${id}/tasks/${taskId}`, { method: "PATCH", body: JSON.stringify(body) }),
  detachTask: (id: number, taskId: number) =>
    http<void>(`${base}/${id}/tasks/${taskId}`, { method: "DELETE" }),
  decisions: (id: number) => http<CampaignDecision[]>(`${base}/${id}/decisions`),
  handovers: (id: number) => http<HandoverDoc[]>(`${base}/${id}/handovers`),
  alerts: (id: number) => http<CampaignAlert[]>(`${base}/${id}/alerts`),
  ackAlert: (id: number, alertId: number) =>
    http<void>(`${base}/${id}/alerts/${alertId}/ack`, { method: "POST" }),
  intel: (id: number) => http<CampaignIntel[]>(`${base}/${id}/intel`),
  addIntel: (id: number, body: { target_task_id?: number; kind?: string; content: string }) =>
    http<CampaignIntel>(`${base}/${id}/intel`, { method: "POST", body: JSON.stringify(body) }),
  wake: (id: number) => http<{ ok: boolean }>(`${base}/${id}/commander/wake`, { method: "POST" }),
  chat: (id: number, message: string) =>
    http<CommanderChatResult>(`${base}/${id}/commander/chat`, { method: "POST", body: JSON.stringify({ message }) }),
  budget: (id: number) => http<{ budget: number; used: number; pct: number }>(`${base}/${id}/budget`),
  setBudget: (id: number, tokenBudget: number) =>
    http<{ token_budget: number }>(`${base}/${id}/budget`, { method: "PUT", body: JSON.stringify({ token_budget: tokenBudget }) }),
};
