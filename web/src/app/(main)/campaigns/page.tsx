"use client";

import * as React from "react";
import Link from "next/link";
import { Loader2, Plus, RefreshCw, Swords, Trash2 } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { http } from "@/lib/api";
import { campaignApi, type Campaign, type CampaignStatus } from "@/lib/campaign";

type ProfileLite = { id: number | string; name: string; model: string; is_default?: boolean };

const squadAgents = [
  { key: "worker_scout", label: "侦察兵", hint: "快速铺面/判断难度" },
  { key: "worker_soldier", label: "士兵", hint: "量产执行单条意图" },
  { key: "worker_general", label: "将军", hint: "高价值目标攻坚" },
] as const;

const defaultSquadWorkers: Record<string, number> = {
  worker_scout: 1,
  worker_soldier: 2,
  worker_general: 1,
};

const goalTemplates: Record<string, { goal: string; description: string }> = {
  url: {
    goal: "对指定 URL 做站点测试：爬取页面与 JS，梳理前端路由、API 端点与参数，登记站点/端点资产并直接验证漏洞。只测授权 URL，不扩展子域名、不做端口扫描。范围：",
    description: "仅 URL 模式（站点 + 端点 + 漏洞验证）",
  },
  full: {
    goal: "对授权范围做资产收集：子域名、IP、端口、站点、端点，并登记到资产图，随后进行漏洞挖掘与验证。范围：",
    description: "全资产模式",
  },
  retest: {
    goal: "对已报告漏洞进行复测：按原复现步骤重新验证，确认是否修复，更新 finding 状态与证据。范围：",
    description: "漏洞复测模式",
  },
};

const statusText: Record<CampaignStatus, string> = {
  draft: "草稿",
  running: "运行中",
  paused: "已暂停",
  done: "已完成",
  failed: "失败",
  timeout: "超时",
  stopped: "已停止",
};

function statusVariant(status: CampaignStatus): "default" | "secondary" | "destructive" | "outline" {
  if (status === "running") return "default";
  if (status === "failed" || status === "timeout") return "destructive";
  if (status === "draft" || status === "stopped") return "outline";
  return "secondary";
}

function fmtTime(sec?: number) {
  if (!sec) return "-";
  return new Date(sec * 1000).toLocaleString();
}

function fmtTokens(n: number) {
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

export default function CampaignsPage() {
  const [items, setItems] = React.useState<Campaign[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [creating, setCreating] = React.useState(false);
  const [name, setName] = React.useState("");
  const [goal, setGoal] = React.useState("");
  const [description, setDescription] = React.useState("");
  const [budget, setBudget] = React.useState("10000000");
  const [maxParallel, setMaxParallel] = React.useState("3");
  const [template, setTemplate] = React.useState("");
  const [profiles, setProfiles] = React.useState<ProfileLite[]>([]);
  const [squadProfile, setSquadProfile] = React.useState<Record<string, string>>({});
  const [squadWorkers, setSquadWorkers] = React.useState<Record<string, number>>(defaultSquadWorkers);
  const [deleteTarget, setDeleteTarget] = React.useState<Campaign | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  React.useEffect(() => {
    void (async () => {
      try {
        const res = await http<{ profiles?: ProfileLite[] }>("/llm/profiles");
        const ps = Array.isArray(res?.profiles) ? res.profiles : [];
        setProfiles(ps);
        const active = ps.find((p) => p.is_default) ?? ps[0];
        if (active) {
          setSquadProfile({
            worker_scout: String(active.id),
            worker_soldier: String(active.id),
            worker_general: String(active.id),
          });
        }
      } catch {
        // LLM 未配置时保持空，创建战役仍可用（由 Commander 回退全局配置）。
      }
    })();
  }, []);

  const load = React.useCallback(async () => {
    try {
      setItems(await campaignApi.list());
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
    const t = window.setInterval(() => void load(), 10000);
    return () => window.clearInterval(t);
  }, [load]);

  function applyTemplate(key: string) {
    setTemplate(key);
    const tpl = goalTemplates[key];
    if (tpl) {
      setGoal(tpl.goal);
      setDescription(tpl.description);
    }
  }

  async function create() {
    if (!goal.trim()) {
      toast.error("请填写战役目标（SRC 范围）");
      return;
    }
    setCreating(true);
    try {
      const pools = squadAgents
        .filter((a) => squadProfile[a.key])
        .map((a) => ({
          agent_key: a.key,
          profile_id: Number(squadProfile[a.key]),
          workers: Math.max(1, Number(squadWorkers[a.key] || 1)),
        }));
      const c = await campaignApi.create({
        name: name.trim() || "SRC 战役",
        description: description.trim(),
        goal: goal.trim(),
        default_worker_pools: pools.length > 0 ? pools : undefined,
        token_budget: budget ? Number(budget) : 0,
        max_parallel_tasks: maxParallel ? Number(maxParallel) : undefined,
      });
      toast.success(`战役 #${c.id} 已创建`);
      setName("");
      setGoal("");
      setDescription("");
      setBudget("10000000");
      setMaxParallel("3");
      setTemplate("");
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setCreating(false);
    }
  }

  async function remove() {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await campaignApi.delete(deleteTarget.id);
      toast.success(`战役 #${deleteTarget.id} 已删除`);
      setDeleteTarget(null);
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setDeleting(false);
    }
  }

  return (
    <div className="flex flex-1 flex-col gap-4 p-4 md:p-6">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 font-semibold text-xl">
            <Swords className="size-5" /> SRC 战役
          </h1>
          <p className="text-muted-foreground text-sm">
            军团模式：指挥官读战况板，按资产簇派单；先资产收集，再漏洞挖掘与验证。
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={() => void load()}>
          <RefreshCw className="size-4" /> 刷新
        </Button>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>新建战役</CardTitle>
          <CardDescription>目标写清授权范围与要达成的结果，启动后会自动创建资产收集任务。</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3 md:grid-cols-3">
          <Input placeholder="名称（可选）" value={name} onChange={(e) => setName(e.target.value)} />
          <Input
            placeholder="Token 预算（默认 10,000,000，0=不限）"
            value={budget}
            inputMode="numeric"
            onChange={(e) => setBudget(e.target.value.replace(/[^0-9]/g, ""))}
          />
          <Input
            placeholder="最大并行任务数（默认 3）"
            value={maxParallel}
            inputMode="numeric"
            onChange={(e) => setMaxParallel(e.target.value.replace(/[^0-9]/g, ""))}
          />
          <select
            className="h-9 w-full rounded-md border bg-background px-2 text-sm md:col-span-3"
            value={template}
            onChange={(e) => applyTemplate(e.target.value)}
          >
            <option value="">选择目标模板（可选，自动填充目标与说明）</option>
            <option value="url">仅 URL 站点测试（不扩展子域/端口）</option>
            <option value="full">全资产收集 + 漏洞挖掘</option>
            <option value="retest">漏洞复测</option>
          </select>
          <Textarea
            className="md:col-span-3"
            placeholder="授权范围与目标，例如：example.com 及其子域，做资产收集、漏洞挖掘与验证"
            value={goal}
            onChange={(e) => setGoal(e.target.value)}
          />
          <Textarea
            className="md:col-span-3"
            placeholder="补充说明（可选）：公司、SRC 平台、禁止事项"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
          <div className="md:col-span-3 rounded-lg border p-3">
            <div className="mb-2 font-medium text-sm">编制与模型（可选）</div>
            <div className="grid gap-2 md:grid-cols-3">
              {squadAgents.map((a) => (
                <div key={a.key} className="rounded-md bg-muted/40 p-2">
                  <div className="font-medium text-xs">{a.label}</div>
                  <div className="mb-1 text-muted-foreground text-[11px]">{a.hint}</div>
                  <select
                    className="mb-1 h-7 w-full rounded-md border bg-background px-1 text-xs"
                    value={squadProfile[a.key] ?? ""}
                    onChange={(e) => setSquadProfile((v) => ({ ...v, [a.key]: e.target.value }))}
                  >
                    <option value="">沿用全局</option>
                    {profiles.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name} · {p.model}
                      </option>
                    ))}
                  </select>
                  <Input
                    className="h-7 text-xs"
                    inputMode="numeric"
                    value={squadWorkers[a.key] ?? 1}
                    onChange={(e) =>
                      setSquadWorkers((v) => ({ ...v, [a.key]: Math.max(1, Number(e.target.value.replace(/[^0-9]/g, "") || 1)) }))
                    }
                  />
                </div>
              ))}
            </div>
          </div>
          <div className="md:col-span-2">
            <Button disabled={creating} onClick={() => void create()}>
              {creating ? <Loader2 className="size-4 animate-spin" /> : <Plus className="size-4" />}
              创建战役
            </Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>战役列表</CardTitle>
          <CardDescription>共 {items.length} 个战役，每 10 秒自动刷新。</CardDescription>
        </CardHeader>
        <CardContent>
          {loading ? (
            <div className="flex items-center gap-2 py-6 text-muted-foreground text-sm">
              <Loader2 className="size-4 animate-spin" /> 加载中…
            </div>
          ) : items.length === 0 ? (
            <div className="py-6 text-muted-foreground text-sm">还没有战役。先创建一个 SRC 范围。</div>
          ) : (
            <Table className="table-fixed">
              <TableHeader>
                <TableRow>
                  <TableHead className="w-[6%]">#</TableHead>
                  <TableHead>名称</TableHead>
                  <TableHead className="w-[13%]">状态</TableHead>
                  <TableHead className="w-[7%]">任务</TableHead>
                  <TableHead className="w-[16%]">Token</TableHead>
                  <TableHead className="hidden w-[17%] lg:table-cell">创建时间</TableHead>
                  <TableHead className="w-[16%] text-right">操作</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((c) => (
                  <TableRow key={c.id}>
                    <TableCell className="truncate font-mono text-xs">{c.id}</TableCell>
                    <TableCell>
                      <div className="truncate font-medium" title={c.name}>
                        {c.name}
                      </div>
                      <div className="truncate text-muted-foreground text-xs" title={c.goal}>
                        {c.goal}
                      </div>
                    </TableCell>
                    <TableCell className="truncate">
                      <Badge variant={statusVariant(c.status)}>{statusText[c.status] ?? c.status}</Badge>
                    </TableCell>
                    <TableCell className="truncate">{c.task_count}</TableCell>
                    <TableCell
                      className="truncate font-mono text-xs"
                      title={c.token_budget > 0 ? `${c.token_used} / ${c.token_budget}` : String(c.token_used)}
                    >
                      {fmtTokens(c.token_used)}
                      {c.token_budget > 0 ? ` / ${fmtTokens(c.token_budget)}` : ""}
                    </TableCell>
                    <TableCell className="hidden truncate text-muted-foreground text-xs lg:table-cell">
                      {fmtTime(c.created_at)}
                    </TableCell>
                    <TableCell className="text-right">
                      <div className="flex items-center justify-end gap-1">
                        <Button asChild size="sm" variant="outline" className="px-2">
                          <Link href={`/campaigns/detail?id=${c.id}`}>进入</Link>
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="px-2 text-muted-foreground hover:text-destructive"
                          title="删除战役"
                          onClick={() => setDeleteTarget(c)}
                        >
                          <Trash2 className="size-4" />
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <AlertDialog open={deleteTarget !== null} onOpenChange={(open) => { if (!open && !deleting) setDeleteTarget(null); }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除战役 #{deleteTarget?.id}？</AlertDialogTitle>
            <AlertDialogDescription>
              将立即停止该战役的指挥官并删除战役记录。已挂载的任务不会被删除，但会从战役中解绑（仍在运行的任务会继续运行）。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>取消</AlertDialogCancel>
            <AlertDialogAction disabled={deleting} onClick={() => void remove()}>
              {deleting ? "删除中…" : "删除"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
