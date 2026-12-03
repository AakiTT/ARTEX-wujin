"use client";

import * as React from "react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { ArrowLeft, ExternalLink, Loader2, Pause, Play, RefreshCw, Send, Square, Swords, Zap } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { http } from "@/lib/api";
import {
  campaignApi,
  type Campaign,
  type CampaignAlert,
  type CampaignBoard,
  type CampaignDecision,
  type CampaignIntel,
  type CampaignTaskRow,
  type HandoverDoc,
} from "@/lib/campaign";

function fmtTime(sec?: number) {
  if (!sec) return "-";
  return new Date(sec * 1000).toLocaleString();
}

function fmtIdle(sec?: number) {
  if (!sec) return "从未";
  const d = Math.max(0, Math.floor(Date.now() / 1000 - sec));
  if (d < 60) return `${d}s`;
  if (d < 3600) return `${Math.floor(d / 60)}m`;
  return `${Math.floor(d / 3600)}h`;
}

function fmtTokens(n?: number) {
  if (!n) return "0";
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

function DetailInner() {
  const sp = useSearchParams();
  const id = Number(sp.get("id") ?? "0");
  const [campaign, setCampaign] = React.useState<Campaign | null>(null);
  const [board, setBoard] = React.useState<CampaignBoard | null>(null);
  const [tasks, setTasks] = React.useState<CampaignTaskRow[]>([]);
  const [decisions, setDecisions] = React.useState<CampaignDecision[]>([]);
  const [handovers, setHandovers] = React.useState<HandoverDoc[]>([]);
  const [alerts, setAlerts] = React.useState<CampaignAlert[]>([]);
  const [intel, setIntel] = React.useState<CampaignIntel[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const [chat, setChat] = React.useState("");
  const [attachId, setAttachId] = React.useState("");
  const [attachCode, setAttachCode] = React.useState("");
  const [newGoal, setNewGoal] = React.useState("");
  const [newDesc, setNewDesc] = React.useState("");

  const load = React.useCallback(async () => {
    if (!id) return;
    try {
      const [c, b, t, d, h, a, i] = await Promise.all([
        campaignApi.get(id),
        campaignApi.board(id),
        campaignApi.tasks(id),
        campaignApi.decisions(id),
        campaignApi.handovers(id),
        campaignApi.alerts(id),
        campaignApi.intel(id),
      ]);
      setCampaign(c);
      setBoard(b);
      setTasks(t);
      setDecisions(d);
      setHandovers(h);
      setAlerts(a);
      setIntel(i);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, [id]);

  React.useEffect(() => {
    void load();
    const t = window.setInterval(() => void load(), 5000);
    return () => window.clearInterval(t);
  }, [load]);

  async function run(fn: () => Promise<unknown>, ok: string) {
    setBusy(true);
    try {
      await fn();
      toast.success(ok);
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  if (!id) return <div className="p-6 text-sm">缺少战役 id</div>;
  if (loading && !campaign)
    return (
      <div className="flex items-center gap-2 p-6 text-muted-foreground text-sm">
        <Loader2 className="size-4 animate-spin" /> 加载战役…
      </div>
    );
  if (!campaign) return <div className="p-6 text-sm">战役不存在</div>;

  const budgetPct = campaign.token_budget > 0 ? Math.min(100, (campaign.token_used * 100) / campaign.token_budget) : 0;
  const terminalStatuses = new Set(["done", "failed", "timeout", "stopped", "cancelled"]);
  const activeTasks =
    board?.tasks.filter((t) => !t.paused && !t.parked && (!terminalStatuses.has(t.status) || t.running_intents > 0)).length ?? 0;

  return (
    <div className="flex flex-1 flex-col gap-4 p-4 md:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2 text-muted-foreground text-sm">
            <Link href="/campaigns" className="inline-flex items-center gap-1 hover:text-foreground">
              <ArrowLeft className="size-4" /> 战役列表
            </Link>
          </div>
          <h1 className="mt-1 flex items-center gap-2 font-semibold text-xl">
            <Swords className="size-5" /> #{campaign.id} {campaign.name}
          </h1>
          <p className="max-w-3xl text-muted-foreground text-sm">{campaign.goal}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={campaign.status === "running" ? "default" : "outline"}>{campaign.status}</Badge>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => void run(() => campaignApi.wake(campaign.id), "已唤醒指挥官")}>
            <Zap className="size-4" /> 唤醒
          </Button>
          {campaign.status === "running" ? (
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => void run(() => campaignApi.pause(campaign.id), "战役已暂停")}>
              <Pause className="size-4" /> 暂停
            </Button>
          ) : (
            <Button size="sm" disabled={busy} onClick={() => void run(() => (campaign.status === "paused" ? campaignApi.resume(campaign.id) : campaignApi.start(campaign.id)), "战役已启动")}>
              <Play className="size-4" /> {campaign.status === "paused" ? "恢复" : "启动"}
            </Button>
          )}
          <Button size="sm" variant="destructive" disabled={busy} onClick={() => void run(() => campaignApi.stop(campaign.id), "战役已停止")}>
            <Square className="size-4" /> 停止
          </Button>
        </div>
      </div>

      <div className="grid gap-3 md:grid-cols-4">
        <Card><CardContent className="pt-4">
          <div className="text-muted-foreground text-xs">任务</div>
          <div className="font-mono font-semibold text-2xl">{tasks.length}</div>
          <div className="text-muted-foreground text-xs">运行中 {activeTasks}</div>
        </CardContent></Card>
        <Card><CardContent className="pt-4">
          <div className="text-muted-foreground text-xs">资产覆盖</div>
          <div className="font-mono font-semibold text-2xl">{board?.assets.tested_assets ?? 0}/{board?.assets.linked_assets ?? 0}</div>
          <div className="text-muted-foreground text-xs">未测 {board?.assets.untested ?? 0} · 范围 {board?.assets.scope_total ?? 0}</div>
        </CardContent></Card>
        <Card><CardContent className="pt-4">
          <div className="text-muted-foreground text-xs">漏洞</div>
          <div className="font-mono font-semibold text-2xl">{board?.tasks.reduce((n, t) => n + t.findings, 0) ?? 0}</div>
          <div className="text-muted-foreground text-xs">高危 {board?.tasks.reduce((n, t) => n + t.high + t.critical, 0) ?? 0}</div>
        </CardContent></Card>
        <Card><CardContent className="pt-4">
          <div className="text-muted-foreground text-xs">Token</div>
          <div className="font-mono font-semibold text-2xl">{campaign.token_used}</div>
          <div className="text-muted-foreground text-xs">{campaign.token_budget > 0 ? `${budgetPct.toFixed(1)}% 已用` : "不限预算"}</div>
        </CardContent></Card>
      </div>

      {alerts.length > 0 && (
        <Card>
          <CardHeader><CardTitle>告警</CardTitle></CardHeader>
          <CardContent className="flex flex-col gap-2">
            {alerts.map((a) => (
              <div key={a.id} className="flex items-center justify-between gap-2 rounded-md border p-2 text-sm">
                <span>
                  <Badge variant={a.level === "error" ? "destructive" : "secondary"}>{a.level}</Badge>{" "}
                  {a.message}
                </span>
                <Button size="sm" variant="ghost" onClick={() => void run(() => campaignApi.ackAlert(campaign.id, a.id), "已确认")}>确认</Button>
              </div>
            ))}
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader><CardTitle>任务泳道</CardTitle><CardDescription>按战役优先级排序；可暂停/恢复、搁置。</CardDescription></CardHeader>
        <CardContent>
          <Table className="table-fixed">
            <TableHeader><TableRow>
              <TableHead>任务</TableHead><TableHead className="w-[11%]">状态</TableHead><TableHead className="w-[13%]">意图</TableHead><TableHead className="w-[10%]">事实/漏洞</TableHead>
              <TableHead className="w-[11%]">Token</TableHead><TableHead className="w-[10%]">最近活动</TableHead><TableHead className="w-[15%] text-right">操作</TableHead>
            </TableRow></TableHeader>
            <TableBody>
              {tasks.length === 0 && <TableRow><TableCell colSpan={7} className="text-muted-foreground text-sm">暂无任务，启动战役会自动创建资产收集任务。</TableCell></TableRow>}
              {tasks.map((t) => {
                const bt = board?.tasks.find((x) => x.task_id === t.task_id);
                return (
                  <TableRow key={t.task_id}>
                    <TableCell>
                      <div className="flex min-w-0 flex-wrap items-center gap-1 font-medium">
                        <Link
                          href={`/function/tasks/detail?id=${t.task_id}`}
                          className="inline-flex items-center gap-1 hover:underline"
                          title="打开任务详情"
                        >
                          #{t.task_id} {t.external_code || t.task_name}
                          <ExternalLink className="size-3 text-muted-foreground" />
                        </Link>
                        {t.agent_key ? <Badge variant="secondary" className="font-normal">{t.agent_key.replace("worker_", "")}</Badge> : null}
                      </div>
                      <div className="truncate text-muted-foreground text-xs" title={t.task_goal}>{t.task_goal}</div>
                    </TableCell>
                    <TableCell className="truncate">
                      <Badge variant="outline">{bt?.running_intents ? "运行中" : t.task_status}</Badge>
                      {t.task_paused && <Badge variant="secondary" className="ml-1">暂停</Badge>}
                      {t.parked && <Badge variant="destructive" className="ml-1">搁置</Badge>}
                    </TableCell>
                    <TableCell className="truncate font-mono text-xs">open {bt?.open_intents ?? 0} / run {bt?.running_intents ?? 0}</TableCell>
                    <TableCell className="truncate font-mono text-xs">{bt?.facts ?? 0} / {bt?.findings ?? 0}</TableCell>
                    <TableCell className="truncate font-mono text-xs" title={String(bt?.tokens ?? 0)}>{fmtTokens(bt?.tokens)}</TableCell>
                    <TableCell className="truncate text-muted-foreground text-xs">{fmtIdle(bt?.last_activity_at)}</TableCell>
                    <TableCell className="truncate text-right">
                      <div className="flex justify-end gap-1">
                        <Button asChild size="sm" variant="ghost" title="打开任务详情">
                          <Link href={`/function/tasks/detail?id=${t.task_id}`}><ExternalLink className="size-4" /></Link>
                        </Button>
                        <Button size="sm" variant="ghost" disabled={busy} onClick={() => void run(() => http(`/tasks/${t.task_id}/control`, { method: "POST", body: JSON.stringify({ action: t.task_paused ? "resume" : "pause" }) }), "已更新任务状态")}>
                          {t.task_paused ? <Play className="size-4" /> : <Pause className="size-4" />}
                        </Button>
                        <Button size="sm" variant="ghost" disabled={busy} onClick={() => void run(() => campaignApi.updateTask(campaign.id, t.task_id, { parked: !t.parked, parked_reason: t.parked ? "" : "human parked" }), "已更新搁置状态")}>
                          {t.parked ? "恢复" : "搁置"}
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
          <div className="mt-3 flex flex-wrap items-end gap-2">
            <Input className="w-40" placeholder="任务 ID" value={attachId} onChange={(e) => setAttachId(e.target.value.replace(/[^0-9]/g, ""))} />
            <Input className="w-40" placeholder="编号 asset-02" value={attachCode} onChange={(e) => setAttachCode(e.target.value)} />
            <Button size="sm" variant="outline" disabled={busy || !attachId} onClick={() => void run(() => campaignApi.attachTask(campaign.id, { task_id: Number(attachId), external_code: attachCode }), "已挂载任务")}>挂载已有任务</Button>
            <Input className="w-56" placeholder="新任务描述" value={newDesc} onChange={(e) => setNewDesc(e.target.value)} />
            <Input className="w-72" placeholder="新任务目标" value={newGoal} onChange={(e) => setNewGoal(e.target.value)} />
            <Button size="sm" disabled={busy || !newGoal.trim()} onClick={() => void run(async () => {
              const t = await http<{ id: string }>("/tasks", { method: "POST", body: JSON.stringify({ description: newDesc || newGoal, goal: newGoal, campaign_id: campaign.id }) });
              await campaignApi.attachTask(campaign.id, { task_id: Number(t.id), external_code: attachCode });
              setNewGoal(""); setNewDesc("");
            }, "已创建并挂载任务")}>新建任务</Button>
          </div>
        </CardContent>
      </Card>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader><CardTitle>指挥官</CardTitle><CardDescription>人工下指令会触发一轮决策；动作受白名单与预算约束。</CardDescription></CardHeader>
          <CardContent className="flex flex-col gap-2">
            <Textarea placeholder="例如：优先测登录与上传；资产覆盖不足先补资产" value={chat} onChange={(e) => setChat(e.target.value)} />
            <div className="flex gap-2">
              <Button size="sm" disabled={busy || !chat.trim()} onClick={() => void run(async () => { await campaignApi.chat(campaign.id, chat); setChat(""); }, "指挥官已响应")}>
                <Send className="size-4" /> 发送指令
              </Button>
              <Button size="sm" variant="outline" disabled={busy} onClick={() => void load()}><RefreshCw className="size-4" /> 刷新</Button>
            </div>
            <div className="mt-2 max-h-72 overflow-auto">
              {decisions.length === 0 && <div className="text-muted-foreground text-sm">还没有决策记录。</div>}
              {decisions.map((d) => (
                <div key={d.id} className="border-b py-2 text-sm last:border-0">
                  <div className="flex items-center gap-2">
                    <Badge variant="outline">{d.action}</Badge>
                    <span className="text-muted-foreground text-xs">{fmtTime(d.created_at)}</span>
                  </div>
                  <div className="mt-1">{d.reason || "-"}</div>
                  <div className="text-muted-foreground text-xs">{d.result}</div>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>

        <div className="flex flex-col gap-4">
          <Card>
            <CardHeader><CardTitle>交接文档</CardTitle></CardHeader>
            <CardContent className="max-h-64 overflow-auto">
              {handovers.length === 0 && <div className="text-muted-foreground text-sm">还没有交接文档。</div>}
              {handovers.map((h) => (
                <div key={h.id} className="border-b py-2 last:border-0">
                  <div className="font-medium text-sm">v{h.version} · {h.title || h.scope}</div>
                  <pre className="mt-1 whitespace-pre-wrap text-muted-foreground text-xs">{h.body}</pre>
                </div>
              ))}
            </CardContent>
          </Card>
          <Card>
            <CardHeader><CardTitle>情报</CardTitle></CardHeader>
            <CardContent className="max-h-56 overflow-auto">
              {intel.length === 0 && <div className="text-muted-foreground text-sm">还没有跨任务情报。</div>}
              {intel.map((i) => (
                <div key={i.id} className="border-b py-2 text-sm last:border-0">
                  <Badge variant="secondary">{i.kind}</Badge> <span>{i.content}</span>
                </div>
              ))}
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}

export default function CampaignDetailPage() {
  return (
    <React.Suspense fallback={null}>
      <DetailInner />
    </React.Suspense>
  );
}
