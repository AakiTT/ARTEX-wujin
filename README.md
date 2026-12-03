<div align="center">

<img src="web/public/logo.png" alt="无尽 WUJIN" width="128" />

# 无尽 · WUJIN

**面向 SRC 的多 Agent 自主渗透测试系统**

从资产收集到漏洞验证，让一支 AI 军团替你打点。

[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-windows%20%7C%20linux%20%7C%20macos-lightgrey.svg)](#快速开始windows)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8.svg)](go.mod)
[![Next.js](https://img.shields.io/badge/Next.js-15-black.svg)](web/package.json)

</div>

---

## 简介

**无尽（WUJIN）** 是一个面向授权 SRC 场景的自主渗透测试系统：保留 [ARTEX](https://github.com/Autumn-27/ARTEX) 的任务级 Planner / Worker 闭环与资产图、探索图、发现与报告能力，并在其之上移植了 [sapper-v2](https://github.com/) 的多 Agent 军团编排思路，形成 **战役（Campaign）** 层。

一个战役 = 一句授权范围内的目标 + 一支可编排的 AI 编制。指挥官读取战况板、按资产簇派单，侦察兵铺面、士兵量产验证、将军攻坚；所有结论以可复现的 finding 落库，过程可回放、可交接、可审计。

> ⚠️ 仅限**获得明确授权**的目标与范围使用。使用者需自行确保测试行为合法合规。

---

## 三种工作模式

| 模式 | 定位 | 适用场景 |
| --- | --- | --- |
| **对话** | 人在环路的主 Agent | 追问细节、让 AI 解释某条流量/发现、临时执行单步操作 |
| **任务** | 单目标的任务闭环（Planner + Worker 池） | 一次明确的打点：资产收集、单点漏洞验证、报告整理 |
| **战役** | 叠加在任务之上的军团层（Commander + 编制 + 战况板） | 多资产、多阶段的长跑 SRC：先铺资产，再持续挖洞与验证 |

> 「战役」才是 sapper 军团逻辑：指挥官不执行具体工具，只做调度与决策；真正的渗透动作仍由任务内的 Worker 完成，因此战役可以随时暂停、回退到任务级接管。

---

## 核心能力

### 战役（Campaign）

- 战役生命周期：草稿 → 运行 → 暂停/恢复 → 完成/停止；支持期限与 Token 预算。
- 一键启动：空战役会自动创建「SRC 资产收集」任务，并注入目标站点。
- 任务泳道：按优先级展示每个任务的意图、事实/漏洞、Token 与最近活动，可单独暂停、恢复、搁置。
- 每个战役可绑定独立的编制池与模型，不影响其他战役。

### 指挥官（Commander）

- 事件唤醒（任务产出事实/漏洞）+ 冷却 + 心跳 + 监督器，避免无意义空转。
- 读取战况板、交接文档与预算状态，输出结构化 JSON 决策。
- 动作白名单由 Go 侧执行：`spawn_task` / `pause_task` / `resume_task` / `park_task` / `hint` / `intel` / `handover` / `mark_campaign_done`。
- 派单去重与频率限制：`external_code` 去重、并发非终态任务上限、每小时派单上限。
- 兼容推理型模型：关闭思考、固定温度、空响应重试，并支持从 reasoning 内容回退解析。

### 编制与模型分层

| 编制 | 角色 | 默认策略 |
| --- | --- | --- |
| `worker_scout` 侦察兵 | 快速铺面、判断难度、登记资产 | 短轮次、短时长 |
| `worker_soldier` 士兵 | 量产执行单条意图、复现与取证 | 长轮次、常规模型 |
| `worker_general` 将军 | 高价值目标攻坚、复杂链路验证 | 更多轮次与更长时限 |

每种编制拥有独立 prompt 与工具绑定，可在战役中分别指定 LLM Profile，实现「侦察用便宜模型、攻坚用强模型」的成本分层。

### 战况板（Board）

聚合任务状态、意图进度、事实与漏洞、资产覆盖、Token 消耗、告警、交接与跨任务情报，是指挥官与人类共用的唯一事实视图。

### 交接与情报

- **交接文档**：按战役/任务/Worker 维度版本化，战役重启或换班后可无缝续跑。
- **跨任务情报**：技巧、凭据、告警、提示可在任务之间流转，避免重复踩坑。

### 预算与监督

- 战役总 Token = 指挥官自身消耗 + 所有挂载任务的活动消耗。
- 80% 触发告警，100% 级联暂停任务并停止 runtime，防止失控消耗。
- Supervisor 周期检查任务停滞、预算与异常状态，并写入告警。

### 继承自 ARTEX

- 资产图与探索图、资产覆盖图、发现（Findings）与复测、报告导出。
- 会话/工具调用回放、流量录制、拦截审批、技能（Skills）与 MCP 工具。
- 多 LLM Profile、故障转移、Agent 绑定与人在环路对话。

---

## 快速开始（Windows）

### 1. 准备数据库

需要一个可用的 **PostgreSQL**（建议 14+，推荐 17）。创建数据库：

```sql
CREATE DATABASE artex;
```

### 2. 解压发布包

```
wujin-v0.1.0-windows-amd64/
├─ wujin.exe             # 单文件后端，已内嵌 Web UI
├─ config.example.json   # 数据库配置示例
└─ SHA256SUMS            # 校验文件
```

校验（可选）：

```powershell
Get-FileHash .\wujin.exe -Algorithm SHA256
# 与 SHA256SUMS 中的值比对
```

### 3. 配置数据库

复制 `config.example.json` 为 `config.json`，填写 PostgreSQL 连接；或直接使用环境变量（优先级更高）：

```powershell
$env:ARTEX_PG_DSN="postgres://user:pass@127.0.0.1:5432/artex?sslmode=disable"
```

### 4. 启动

```powershell
.\wujin.exe -addr 127.0.0.1:8787 -data .\data -proxy=
```

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-addr` | `:8787` | HTTP 监听地址 |
| `-data` | 可执行文件同级 `data/` | 数据目录（会话、文件、截图等） |
| `-proxy` | `127.0.0.1:8788` | 流量录制代理地址，`-proxy=` 关闭 |

首次启动会自动建表。浏览器打开 `http://127.0.0.1:8787`，按引导设置访问密码后登录。

### 5. 配置 LLM

进入 **系统 → LLM 配置**，新增 OpenAI 兼容 Profile：

- **Base URL**：如 `https://api.openai.com/v1`、`https://api.deepseek.com/v1` 或任意兼容网关
- **API Key**
- **Model**：如 `gpt-4.1`、`deepseek-chat` 等

保存并激活后可先在「对话」页验证连通性，再进入战役。

### 6. 发起第一个战役

1. 打开 **战役 → 新建战役**，写清**授权范围**与要达成的结果，例如：
   > `example.com 及其子域，先做资产收集与端点枚举，再验证可复现漏洞并产出报告。仅限该范围。`
2. 设置 Token 预算（建议首跑 5M–10M）与编制模型。
3. 点击启动：系统会自动创建资产收集任务，指挥官开始读取战况板并派单。
4. 在战役详情页观察：任务泳道、指挥官决策、交接文档、跨任务情报与告警。
5. 任务泳道中的任务标题可直接跳转到任务详情，查看会话、发现、资产覆盖与报告。

---

## 从源码构建

依赖：Go 1.24+（允许自动下载 toolchain）、Node.js 20+、npm。

```bash
# 1. 构建前端静态站点
cd web
npm ci
npm run build:static

# 2. 复制静态产物到后端内嵌目录
#    Windows:
robocopy .\out ..\server\webui\dist /MIR
#    Linux/macOS:
#    rsync -a --delete ./out/ ../server/webui/dist/

# 3. 构建单文件二进制（内嵌 Web UI）
cd ..
go build -tags embedui -o wujin.exe ./cmd/artex
```

开发模式（前后端分离热更新）参见仓库内 `dev.sh` / `start.sh`。

---

## 目录结构

```
cmd/artex/            # 入口：横幅、参数、服务启动
agent/                # Planner / Worker / ChatAgent、prompt 与工具目录
server/               # HTTP API、引擎、战役指挥官与监督器
  campaign.go         # 战役 API、启动/暂停/恢复/预算/监督
  campaign_commander.go # 指挥官 LLM 循环与动作执行
  webui/dist/         # 内嵌前端产物（构建时生成）
db/                   # PostgreSQL 访问层与 schema
web/                  # Next.js 前端（战役、任务、发现、系统设置）
skills/               # 技能目录（每个子目录一个 SKILL.md）
```

---

## 常见问题

**前端页面打不开 / 仍是旧界面**
浏览器强制刷新（Ctrl+F5）。发布包已内嵌前端，升级时请整体替换 `wujin.exe` 并重启。

**LLM 调用成功但指挥官不输出动作**
确认模型为 OpenAI 兼容接口且支持 `chat/completions`；指挥官请求会关闭 thinking、温度固定为 0，若网关仍把内容放进 `reasoning` 字段，系统会自动回退解析。

**战役消耗过快**
降低 Worker 数量、缩小授权范围，或把侦察编制指向更便宜的模型；在预算达到 80% 时会先收到告警。

**任务被自动暂停**
检查战役预算是否触顶、监督器是否判定停滞；在任务泳道可单独恢复任务。

---

## 与上游的关系

本项目是 [ARTEX](https://github.com/Autumn-27/ARTEX) 的二开分支，保留其上游提交历史与 **AGPL-3.0** 许可证；军团模式参考了 sapper-v2 的多 Agent 编排设计（commander / board / worker 编制 / 共享事实图 / 交接与情报）。

上游能力与文档请参考 [Autumn-27/ARTEX](https://github.com/Autumn-27/ARTEX) 与 [RuoJi6/ARTEX](https://github.com/RuoJi6/ARTEX)。

---

## 安全与合规

- 本项目仅用于**已获得书面授权**的渗透测试、SRC 众测与安全研究。
- 使用者应遵守目标平台的 SRC 规则与当地法律法规，对使用本工具产生的一切行为负责。
- 默认配置不会主动扫描任何目标；所有任务、战役均需人工填写授权范围后启动。

---

## License

[AGPL-3.0](LICENSE)
