<p align="right">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center">
  <img src=".github/assets/readme/zh/hero.svg" width="100%" alt="Better Context Engine — 可自部署的 Go 代码上下文引擎，实时 AST 分块、三路并行召回（BM25、AST/路径结构、pgvector）与交叉重排，5 秒预算内精准送达代码片段。" />
</p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26" /></a>
  <a href="https://hub.docker.com/r/bifang1199/better-context-engine"><img src="https://img.shields.io/badge/docker-bifang1199%2Fbetter--context--engine-2496ED?logo=docker&logoColor=white" alt="Docker" /></a>
  <a href="#快速开始"><img src="https://img.shields.io/badge/PostgreSQL-pgvector-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL pgvector" /></a>
  <a href="https://huggingface.co/ModaLeap/Canto-0.6B"><img src="https://img.shields.io/badge/Hugging%20Face-Canto--0.6B-FFD21E?logo=huggingface&logoColor=000" alt="Hugging Face Canto-0.6B" /></a>
  <a href="#许可证"><img src="https://img.shields.io/badge/license-PolyForm%20NC%201.0-2BB8B2" alt="PolyForm NC 1.0" /></a>
  <a href="https://t.me/+b4fj3lJZBuEyZjQ9"><img src="https://img.shields.io/badge/Telegram-group-26A5E4?logo=telegram&logoColor=white" alt="Telegram 群组" /></a>
</p>

<p align="center">
  <sub><a href="https://bce-doc.wxnext.top">完整文档</a> · <a href="https://github.com/linqiu919/bce-tool-rs">bce-tool（MCP / CLI）</a> · 友链 · <a href="https://linux.do">🐧 LinuxDO</a></sub>
</p>

Better Context Engine（BCE）是以 Go 编写的单二进制代码上下文引擎，实时索引代码库，在 **5 秒延迟预算**内为 AI 编程助手返回精选代码片段。仅依赖 **PostgreSQL（含 pgvector）** 与一个模型端点（个人使用也可换成 SQLite 单文件，实验性），无需独立向量数据库或消息队列。

> [!NOTE]
> 上传的源码以 **AES-256-GCM** 加密落库。blob 按内容寻址（`sha256(path+content)`）跨用户去重，同一仓库的兄弟分支与 worktree 仅按差异占用存储。

---

<p align="center" id="界面预览">
  <img src=".github/assets/readme/zh/section-01-proof.svg" width="100%" alt="01 界面与实证：每个召回片段，都有据可查。" />
</p>

BCE 内置控制台（`go:embed` 嵌入，支持中英双语与明暗主题），可直接查看每个代码片段的三路召回归因、排查项目索引体检状态，并在页面实时调整模型与检索参数，无需重新发版。

| 检索调试（片段归因与评测用例） | 我的项目与索引体检 |
| :---: | :---: |
| ![检索调试](.github/assets/bce-search.png) | ![我的项目](.github/assets/bce-projects.png) |

<p align="center">
  <img src=".github/assets/bce-admin-settings.png" alt="系统设置 — 嵌入、重排与语言模型配置" width="100%" />
</p>

<details>
<summary><b>展开全部控制台截图（工作区与管理后台 · 共 11 张）</b></summary>

<br />

**工作区**

| 概览 | MCP 用量 |
| :---: | :---: |
| ![概览](.github/assets/bce-overview.png) | ![MCP 用量](.github/assets/bce-mcp-usage.png) |

| MCP 客户端接入 | Agent Skill 接入 |
| :---: | :---: |
| ![MCP 客户端](.github/assets/bce-mcp.png) | ![Agent Skill](.github/assets/bce-skill.png) |

<p align="center">
  <img src=".github/assets/bce-account.png" alt="账户设置" width="100%" />
</p>

**管理后台**

| 用户管理 | 数据分析 |
| :---: | :---: |
| ![用户管理](.github/assets/bce-admin-users.png) | ![数据分析](.github/assets/bce-admin-analytics.png) |

| 全部项目 | MCP 管理 |
| :---: | :---: |
| ![全部项目](.github/assets/bce-admin-projects.png) | ![MCP 管理](.github/assets/bce-admin-mcp.png) |

| 配额与限流 | 公告管理 | 审计日志 |
| :---: | :---: | :---: |
| ![配额与限流](.github/assets/bce-admin-quota.png) | ![公告管理](.github/assets/bce-admin-announcements.png) | ![审计日志](.github/assets/bce-admin-audit.png) |

</details>

---

<p align="center" id="工作原理">
  <img src=".github/assets/readme/zh/section-02-capabilities.svg" width="100%" alt="02 机制与核心能力：三路并行召回，严守 5 秒预算。" />
</p>

<p align="center">
  <img src=".github/assets/readme/zh/architecture.svg" width="100%" alt="BCE 实时增量索引与 5 秒预算三路检索架构图：上方为增量探测、AES-256-GCM 加密、AST 分块与后台异步补嵌；下方为 BM25、AST/路径结构与 pgvector 1-bit 粗筛三路并行召回、RRF 融合与重排精选。" />
</p>

1. **实时增量入库** – 客户端通过 `/blobs/missing` 或 `/checkpoint-blobs` 仅上传差异文件；入库即写入 AST 分块，项目立即可查，向量在后台异步补齐。
2. **三路并行召回** – BM25 词法（内存词频缓存，支持 `camelCase`/`snake_case` 拆分）+ 路径/AST 符号结构打分 + `pgvector` 语义打分（默认开启 1-bit 二值量化粗筛），经 RRF 融合。可在**系统设置 → 检索调优**中调整 BM25、结构和语义权重，或一键恢复默认值 `1:1:1`。例如，`1:1:2` 将语义通道的贡献加倍。权重支持非负小数，设为 0 的通道不参与融合，至少一项须大于 0；若启用的通道都没有结果，该次查询按 `1:1:1` 兜底。保存后对后续查询生效，无需重建索引。
3. **重排精选与宽泛兜底** – 交叉编码器重排后做单文件上限控制、相邻片段合并与小片段扩展；首轮匹配偏弱时自动切入宽泛模式（LLM 子查询分解、清单先验、骨架化摘录）。

> [!IMPORTANT]
> 每次检索受统一的 **5 秒总预算**约束。词扩展、重排、内联补嵌等模型环节均支持独立冷却降级而不让请求失败；即便未配置任何模型，词法与结构两路依然始终可用。

### 核心能力一览

- **检索与缓存** – RRF 三路融合、交叉编码器重排、无状态 `path_prefix`/`exclude_paths` 路径过滤、输出尾 `<more_candidates>` 截断候选线索、并发相同请求自动合并（single-flight），配置 Redis 后支持同快照结果缓存。
- **索引与生命周期** – tree-sitter AST 结构分块（8 种语言方法级 grammar，正则与滑窗兜底）、按模型 ID 隔离向量且换模型自动补嵌、闲置项目自动清理（默认 60 天；管理员可在「配额与限流」中设置新账号的默认值，用户可在账户设置中调整或关闭）。
- **接入与安全** – 兼容 ace-tool-rs 类客户端（`/blobs/missing`、`/batch-upload`、`/checkpoint-blobs`、`/agents/codebase-retrieval`、`/prompt-enhancer`），个人令牌（`bce_`）与受限访问令牌（`bcek_`）仅存 SHA-256，支持每用户 RPM / 日配额 / 存储上限、可选邮箱验证码注册（Turnstile、域名白名单）与 LinuxDo OAuth、Argon2id 密码、通行密钥、CSRF、RBAC 与审计日志。
- **技术栈与生态** – Go 1.26（CGO，tree-sitter）+ 嵌入式 React 17 控制台 · PostgreSQL 16 + pgvector，或 SQLite（实验性）（可选 Redis） · 多架构镜像（`amd64` / `arm64`，端口 `18181`） · 配套生态：[bce-tool](https://github.com/linqiu919/bce-tool-rs)（MCP / CLI）、[dsh-bce](https://github.com/linqiu919/dsh-bce)（DeepSeek Harness 一键提示增强插件）。

---

<p align="center" id="快速开始">
  <img src=".github/assets/readme/zh/section-03-quickstart.svg" width="100%" alt="03 快速开始与接入：一条命令部署，接入任意智能体。" />
</p>

### Docker Compose（推荐）

```bash
cp .env.example .env    # 替换其中的密钥与 MODEL_API_KEY
docker compose up -d
```

打开 [http://localhost:18181](http://localhost:18181)，使用 `admin` 登录（密码为 `.env` 中的 `BOOTSTRAP_ADMIN_PASSWORD`）。

> [!TIP]
> 需要一并启动本地 Ollama 时：`docker compose --profile models up -d`。

### SQLite 轻量部署（实验性）

只有一台小机器、个人或几个人使用时，可以不装 PostgreSQL，数据全部保存在一个 SQLite 文件里：

```bash
cp .env.example .env    # 替换其中的密钥与 MODEL_API_KEY
docker compose -f compose.sqlite.yaml up -d
```

| | PostgreSQL（默认，推荐） | SQLite（实验性） |
| :--- | :--- | :--- |
| 适合 | 多人团队、公网服务、大量仓库 | 个人或小团队的单台机器 |
| 组件 | BCE + PostgreSQL（pgvector） | 仅 BCE 一个容器 |
| 检索流程 | 完整的混合检索 | 相同，向量在 BCE 进程内精确打分 |
| 限制 | 无特殊限制 | 只允许一个 BCE 进程；写入串行；不能放在网络盘上 |

- **启用方式**：`BCE_DATABASE_URL=sqlite:///data/bce.db`（三个斜杠后是绝对路径），且必须设置 `BCE_ENCRYPTION_KEY`。
- **备份**：先停止 BCE，再复制整个数据目录（包括 `bce.db-wal`、`bce.db-shm`），不要在运行中只复制 `bce.db`。`BCE_ENCRYPTION_KEY` 要另外保管，丢失后代码内容无法解密。
- **切换后端**：两种后端之间没有数据迁移工具，切换后客户端会在下次检索时重新上传并索引，账号与配置需要重新设置。

### 本地开发

```bash
npm install --prefix ui && npm run build --prefix ui
BOOTSTRAP_ADMIN_PASSWORD=development-admin-password DEMO_DATA=true go run ./cmd/server
```

未设置 `BCE_DATABASE_URL` 时自动使用内存存储，适合快速本地体验。

### 接入客户端

任选其一并指向你的 BCE 部署地址，首次检索会自动完成上传与索引。完整接入教程见 **[bce-doc.wxnext.top](https://bce-doc.wxnext.top)**。

| 接入方式 | 工作方式 | 适用场景 |
| :--- | :--- | :--- |
| **MCP**（`bce-tool`） | 在 Cursor、Claude Code 等客户端中配置 `bce-tool`（或任意 `ace-tool-rs` 类客户端） | 常驻 IDE / 编程智能体会话 |
| **Agent Skill** | 将 [`skills/bce/SKILL.md`](skills/bce/SKILL.md) 放入智能体 skills 目录并配置 `BCE_BASE_URL`、`BCE_TOKEN`（各端路径见站点 `/#skill` 页） | 按需一次性 `npx bce-tool --search`，无需常驻进程 |
| **HTTP API** | 携带云端项目 `project_id` 直接请求 `POST /agents/codebase-retrieval` | CI 流水线、自定义 Agent、团队共享仓库 |

| 令牌类型 | 前缀 | 权限与归属 |
| :--- | :--- | :--- |
| **个人令牌** | `bce_...` | 全权限（账户设置页生成）；用量、配额与增强上下文归属调用用户 |
| **受限访问令牌** | `bcek_...` | 明文仅展示一次；可授予云端项目的 `search` / `ingest` 权限，或配置 MCP 入口的 `config_read` / `config_write` 权限（仅管理员），支持项目白名单、有效期与随时吊销 |

**通过 MCP 管理配置**：管理员的 Agent 可连接 `<BCE_BASE_URL>/mcp`（Streamable HTTP，`Authorization: Bearer <令牌>`），查看、测试、调优、修改和重置检索配置。在 **账户设置 → 访问令牌** 新建令牌，用途选「让 Agent 管理配置」。影响排序的修改须先通过调优对比；服务地址和向量模型须在 **系统设置** 中确认；API Key 始终不可见。

---

<p align="center" id="模型配置">
  <img src=".github/assets/readme/zh/section-04-models.svg" width="100%" alt="04 模型与云端项目：兼容云端模型、私有权重与云端快照。" />
</p>

### 模型配置方案

全部模型通路均可在 **管理后台 → 系统设置 → 模型服务** 实时修改或通过环境变量指定；不配模型时仍可走词法 + 结构两路检索。

#### 1. 出厂默认（硅基流动）

一个 `MODEL_API_KEY` 配合默认端点 `https://api.siliconflow.cn/v1` 即可覆盖全部通路（亦可切换为本地 Ollama / vLLM）：

| 通路 | 默认模型 | 说明 |
| :--- | :--- | :--- |
| Embedding | `Qwen/Qwen3-Embedding-8B` | 4096 维 |
| 重排 | `Qwen/Qwen3-Reranker-8B` | Jina/Cohere 兼容 `/rerank` |
| 提示增强 | `Qwen/Qwen3.5-9B` | OpenAI chat 协议 |
| 代码摘要 | `Qwen/Qwen3-8B` | 与提示增强共用端点与 Key |

#### 2. 官方实例推荐配置

| 通路 | 模型 | 提供方 |
| :--- | :--- | :--- |
| Embedding | `voyage-code-4`（1024 维） | Voyage AI（`https://api.voyageai.com/v1`） |
| 重排 | `rerank-3`（Top-K 50） | Voyage AI（共用端点与 Key） |
| 提示增强 | `google/gemini-4-hydrogen`（`google-ai-studio,google-vertex`） | OpenRouter |
| 代码摘要 | `deepseek/deepseek-v4.1-flash-1017`（每轮预算 10 次） | OpenRouter |

在 **系统设置 → 模型服务 → 嵌入 → 接口兼容选项** 中开启 **区分查询与文档（`input_type`）**（若指定自定义维度，同时将 **维度参数字段** 选为 `output_dimension`）。

#### 3. 推荐自部署模型 — `ModaLeap/Canto-0.6B`

如需内网私有化部署、零云端嵌入/重排费用，推荐使用 [**ModaLeap/Canto-0.6B**](https://huggingface.co/ModaLeap/Canto-0.6B)（Apache-2.0，BF16 约 1.3 GB / Apple Silicon MLX 8-bit 约 742 MB），单份 0.6B 权重同时提供 1024 维代码向量与单通 8K Listwise 重排：

| 通路 | 模型 | 说明 |
| :--- | :--- | :--- |
| Embedding | `canto-0.6b`（1024 维） | 开启 **区分查询与文档（`input_type`）**，使 BCE 按 `query` / `document` 区分查询与文档 |
| 重排 | `canto-0.6b`（Top-K 16–24） | 与嵌入共用权重与端点；亦可开启 **独立重排服务** 混搭云端 `rerank-3`（Top-K 50）兼顾零向量成本与跨仓校准 |

> [!TIP]
> `Canto-0.6B` 使用自定义双向注意力（`modeling_canto.py`），需以轻量 PyTorch / MLX 服务暴露 `/v1/embeddings` 与 `/v1/rerank`（暂不支持原生 Ollama/vLLM 直接加载）；开启 Flash/cuDNN SDPA 后单卡 8K 显存约 2.7 GB，亦支持 Apple Silicon MLX 原生运行。

<details>
<summary><b>增强模型选型建议（实战经验）</b></summary>

- **一模多用** – 除 `/prompt-enhancer` 改写外，还负责检索中的中文词扩展与宽泛查询子查询分解；摘要模型与它共用地址与 Key。
- **准确优先于速度** – 增强的价值在于点中真正根因（具体常量、调用点或状态缺陷），而非罗列泛泛的排查清单（官方实例 `gemini-4-hydrogen` 单次耗时约 7–11s）。
- **摘要可选更快更省的模型** – 摘要调用量大、只需一两句描述；服务商顺序仅为优先级（允许回退），选非 Google 摘要模型同样可用。
- **强制思考模型也能用** – 经 OpenRouter 调用默认关闭思考；若模型拒绝关闭（如 Gemini），服务端会自动改用最低思考档重试一次。

</details>

### 云端项目（实验性）

> [!NOTE]
> 默认关闭。启用前需管理员在 **管理后台 → 系统设置 → 常规** 中手动开启（关闭后仅禁止新建，已有项目照常同步与检索）。

云端项目将代码快照托管在服务端并原子发布，供任意 Agent 直接通过 HTTP 携带 `project_id` 检索，与本地 MCP 工作区共用同一套内容寻址存储与混合检索管线：

- **推送同步（`Push`）** – 在 CI 或本地运行 `bce-agent --once` 增量上传并调用 `POST /projects/{id}/publish` 原子发布；服务端不存任何 Git 凭证，天然适合内网仓库。
- **远程仓库（`Git`）** – 填入仓库地址（公开库或只读 PAT），由单并发后台 Worker 经本机 SSRF 过滤代理受控浅拉取（`ls-remote` 跳过未变 commit、`--depth=1` 浅克隆）。支持手动、定时与 GitHub / Gitea / GitLab Webhook（`POST /webhooks/git/{id}`）。

```bash
# CI / 终端推送发布
bce-agent --once \
  --server https://bce.example.com \
  --token "$BCE_TOKEN" \
  --project-id "$BCE_PROJECT_ID"

# HTTP 检索
curl -s https://bce.example.com/agents/codebase-retrieval \
  -H "Authorization: Bearer $BCE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"project_id":"mp_...","information_request":"认证逻辑在哪里实现？"}'

# 或通过 CLI 免 clone 直查云端项目（bce-tool 0.0.11+）
npx -y bce-tool --base-url https://bce.example.com --token "$BCE_TOKEN" \
  --project-id "$BCE_PROJECT_ID" --search "认证逻辑在哪里实现？"
```

> [!IMPORTANT]
> 远程 Git 默认仅允许 `https://` 且封禁私网/回环与云元数据 IP；未配置 `BCE_GIT_ALLOWED_HOSTS` 时仅管理员可新建远程仓库。内网自部署可通过 `BCE_GIT_ALLOW_HTTP` 与 `BCE_GIT_ALLOW_PRIVATE_HOSTS` 显式放开（云元数据始终封禁）。

---

<p align="center" id="配置项">
  <img src=".github/assets/readme/zh/section-05-config.svg" width="100%" alt="05 配置与开发：无独立向量库，按需开启能力。" />
</p>

### 核心必填与常用配置

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `BCE_ADDR` | `:18181` | HTTP 监听地址 |
| `BCE_DATABASE_URL` | 空 | PostgreSQL 连接 URL，或 `sqlite:///data/bce.db`（实验性）；留空使用内存存储 |
| `BCE_ENCRYPTION_KEY` | 空 | AES-256-GCM 源码加密密钥（使用 PostgreSQL 或 SQLite 时必填） |
| `BCE_ENCRYPT_MODEL_KEYS` | `false` | 设为 `true` 后，后台保存的模型 API Key 用 `BCE_ENCRYPTION_KEY` 加密存储，已有密钥在启动时自动转换。旧备份和数据库空闲页里仍可能留有明文，建议开启后更换密钥。回退到 v0.5.2 及更早版本前，须先改回 `false` 并重启一次。 |
| `BOOTSTRAP_ADMIN_USERNAME` | `admin` | 首个管理员用户名 |
| `BOOTSTRAP_ADMIN_PASSWORD` | 自动生成 | 首个管理员密码（省略时生成值打印到日志） |
| `COOKIE_SECURE` | `false` | 部署在 HTTPS 之后时设为 `true` |
| `MODEL_API_KEY` | 空 | 全部模型通路共享的 Bearer Key（本地服务忽略） |
| `BCE_REDIS_ADDR` | 空 | 可选 Redis 地址（`host:port`），用于限流、检索缓存与注册验证码 |

<details>
<summary><b>展开全部环境变量（模型参数 / Redis 与注册登录 / 远程 Git 安全项）</b></summary>

<br />

**会话与演示**

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `SESSION_TTL` | `24h` | 本地会话有效期 |
| `DEMO_DATA` | `true` | 播种演示仓库与开发者账户 |
| `BCE_REDIS_PASSWORD` | 空 | Redis 密码 |
| `BCE_REDIS_DB` | `0` | 所有 BCE 键使用的 Redis 逻辑库编号，共用实例时建议选择独立库。检索结果缓存需要 `BCE_ENCRYPTION_KEY`，加密保存代码片段，最长六小时。 |

**进程内缓存**

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `BCE_TF_CACHE_MB` | `0` | BM25 词频缓存上限（MB）；`0` 表示默认值：PostgreSQL 为 192，SQLite 为 48 |
| `BCE_BLOB_CACHE_MB` | `0` | 文件内容与分块缓存上限（MB），路径与快照清单另占其 1/4 和 1/8；`0` 表示默认值：PostgreSQL 为 256，SQLite 为 64 |

**模型端点与微调**

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `EMBEDDING_PROVIDER` | `openai-compatible` | 可选 `ollama` / `openai-compatible` |
| `EMBEDDING_URL` | `https://api.siliconflow.cn/v1` | Embedding 服务端点 |
| `EMBEDDING_MODEL` | `Qwen/Qwen3-Embedding-8B` | 代码/查询嵌入模型 |
| `EMBEDDING_DIMENSIONS` | 空 | 选填，向模型请求的向量维度；留空用模型默认 |
| `RERANKER_MODEL` | `Qwen/Qwen3-Reranker-8B` | 交叉编码器重排模型（复用嵌入端点与 Key） |
| `RERANKER_TOP_K` | `24` | 送入重排的融合候选数量 |
| `ENHANCER_URL` | `https://api.siliconflow.cn/v1` | 提示增强 LLM 端点 |
| `ENHANCER_MODEL` | `Qwen/Qwen3.5-9B` | 提示增强、中文词扩展与宽泛子查询分解模型 |
| `BCE_EXPANSION_CONCURRENCY` | `0` | 正数启用异步扩词复用并限制每个进程的并发数（可从 2 开始）。满载时新问题跳过扩词。默认 0 保持请求结束时取消，不复用扩词。 |
| `SUMMARY_MODEL` | `Qwen/Qwen3-8B` | 代码摘要模型（共用增强端点与 Key）；设为 `none` 关闭 |

启用后，扩词可在检索返回后继续执行，单次总时长最多 5 秒。相同请求共享一次调用，每个进程最多缓存 2048 条成功结果，有效期 6 小时。Redis 已缓存的首轮结果仍可直接命中，后续未命中时复用扩词可能改变排序，建议先用代表性查询评测。

**注册、邮件与 OAuth**

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `BCE_PUBLIC_URL` | 空 | 对外访问地址（如 `https://bce.example.com`），用于拼接 OAuth 回调地址。通行密钥要求它是 HTTPS 域名，更换域名后已有的通行密钥会失效 |
| `SMTP_HOST` / `SMTP_PORT` | `smtp.gmail.com` / `587` | 注册验证码发信服务器 |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | 空 | 发信账号；未配置时不开放邮箱注册 |
| `SMTP_FROM` | 同 `SMTP_USERNAME` | 发件人地址 |
| `TURNSTILE_SITE_KEY` / `TURNSTILE_SECRET_KEY` | 空 | Cloudflare Turnstile 注册人机校验 |

接入 LinuxDo 或自有的 OAuth2 / OpenID Connect 授权系统时，配置 `BCE_PUBLIC_URL`，在授权系统中登记回调地址 `{BCE_PUBLIC_URL}/api/v1/auth/oauth/callback`，然后在管理后台「系统设置 › 登录认证」中填写。接入 LinuxDo 时，三个地址依次填 `https://connect.linux.do/oauth2/authorize`、`https://connect.linux.do/oauth2/token`、`https://connect.linux.do/api/user`，授权范围留空，用户 ID 字段填 `id`，用户名字段填 `username`。

模型服务因账户余额不足拒绝请求时，BCE 可以发送通知：在「系统设置 › 推送通知」中添加渠道即可，支持 Bark、PushPlus、Server酱、Telegram、企业微信、钉钉、飞书和自定义 Webhook。未添加渠道时不发送。

**远程 Git（云端项目）**

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `BCE_GIT_ALLOWED_HOSTS` | 空 | 允许普通用户同步的远程 Git 域名白名单（逗号分隔，支持 `*.example.com`） |
| `BCE_GIT_ALLOW_PRIVATE_HOSTS` | `false` | 设为 `true` 允许内网自部署拉取私网/回环 IP 与内网域名仓库（云元数据始终封禁） |
| `BCE_GIT_ALLOW_HTTP` | `false` | 设为 `true` 允许内网自部署使用 `http://` 协议远程仓库 |
| `BCE_GIT_MAX_REPO_MB` | `200` | 单次远程 Git 浅克隆临时磁盘上限（MB） |
| `BCE_GIT_SYNC_TIMEOUT` | `3m` | 单次远程 Git 同步超时时间 |

</details>

### 对话模型覆盖参数

在 **系统设置 → 模型服务 → 语言模型 → 高级参数覆盖** 中，为两个用途分别填写 JSON 对象，每组最多 4096 字节。提示增强覆盖参数仅用于 `/prompt-enhancer`，不影响检索扩词和查询分解。即使两个模型同名，摘要仍使用独立配置。保存前可点击 **测试连接** 验证。

根据渠道要求，可填写 `{"reasoning_effort":"none"}` 或 `{"enable_thinking":false}` 关闭思考。JSON 中的思考参数优先于上方的 OpenRouter 思考选项。

覆盖 Token 上限可能导致输出被截断。提示增强默认允许输出 700 个 Token，摘要按每批代码块数量乘以 80 计算上限。单独添加 `max_completion_tokens` 会保留默认的 `max_tokens`，如需删除后者，请将其设为 `null`。覆盖按顶层字段生效，嵌套对象整体替换。字段值设为 `null` 可移除该字段，清空输入框可恢复默认值。`model`、`messages` 和 `stream` 由 BCE 管理。请勿在此填写密钥。

### 开发与构建

```bash
go test ./...
npm run build --prefix ui
```

生产容器先构建前端再通过 `go:embed` 嵌入 `bce-server`（因 tree-sitter AST 分块器以 CGO 编译），并同时内置 `bce-agent`。

---

### Star History

<p align="center">
  <a href="https://www.star-history.com/?repos=linqiu919%2Fbetter-context-engine&type=date&legend=top-left">
    <img src="https://api.star-history.com/image?repos=linqiu919/better-context-engine&type=date&legend=top-left" alt="Star History Chart" />
  </a>
</p>

### 赞赏支持

如果 BCE 对你有帮助，欢迎通过微信赞赏支持项目持续维护：

<p align="center">
  <img src=".github/assets/wechat-sponsor.jpg" width="240" alt="微信赞赏码" />
</p>

### 许可证

[PolyForm Noncommercial 1.0.0](LICENSE)——个人与非商业用途免费（研究、学习、个人项目、公益组织、教育机构等）。

> [!WARNING]
> **商业用途需单独授权**，请提 issue 或联系 [@linqiu919](https://github.com/linqiu919) 洽谈商业许可。
