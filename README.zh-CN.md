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
2. **三路并行召回** – BM25 词法（内存词频缓存，支持 `camelCase`/`snake_case` 拆分）+ 路径/AST 符号结构打分 + `pgvector` 语义打分（默认开启 1-bit 二值量化粗筛），经 RRF 融合并支持在线调整各路权重（详见 [检索调优](https://bce-doc.wxnext.top/#/selfhost-tuning)）。
3. **重排精选与宽泛兜底** – 交叉编码器重排后做单文件上限控制、相邻片段合并与小片段扩展；首轮匹配偏弱时自动切入宽泛模式（LLM 子查询分解、清单先验、骨架化摘录）。

> [!IMPORTANT]
> 每次检索受统一的 **5 秒总预算**约束。词扩展、重排、内联补嵌等模型环节均支持独立冷却降级而不让请求失败；即便未配置任何模型，词法与结构两路依然始终可用。

### 核心能力一览

- **检索与缓存** – RRF 三路融合、交叉编码器重排、无状态 `path_prefix`/`exclude_paths` 路径过滤、输出尾 `<more_candidates>` 截断候选线索、并发请求合并（single-flight），可选加密 Redis 检索缓存。
- **索引与生命周期** – tree-sitter AST 结构分块（8 种语言方法级 grammar，正则与滑窗兜底）、按模型 ID 隔离向量且换模型自动补嵌、可配置的闲置项目自动清理。
- **接入与安全** – 兼容 ace-tool-rs 类客户端（`/blobs/missing`、`/batch-upload`、`/checkpoint-blobs`、`/agents/codebase-retrieval`、`/prompt-enhancer`），个人令牌（`bce_`）与受限访问令牌（`bcek_`）仅存 SHA-256，支持每用户配额、邮箱验证码注册（Turnstile）、OAuth / LinuxDo、Argon2id、通行密钥、CSRF、RBAC 与审计日志。
- **技术栈与生态** – Go 1.26（CGO，tree-sitter）+ 嵌入式 React 17 控制台 · PostgreSQL 16 + pgvector 或 SQLite（实验性），可选 Redis · 多架构镜像（`amd64` / `arm64`，端口 `18181`） · [bce-tool](https://github.com/linqiu919/bce-tool-rs)（MCP / CLI）与 [生态插件](https://bce-doc.wxnext.top/#/plugins)。

---

<p align="center" id="快速开始">
  <img src=".github/assets/readme/zh/section-03-quickstart.svg" width="100%" alt="03 快速开始与接入：一条命令部署，接入任意智能体。" />
</p>

### Docker Compose（推荐）

```bash
cp .env.example .env    # 替换其中的密钥与 MODEL_API_KEY
docker compose up -d
```

打开 [http://localhost:18181](http://localhost:18181)，使用 `admin` 登录（密码为 `.env` 中的 `BOOTSTRAP_ADMIN_PASSWORD`）。需要一并启动本地 Ollama 时：`docker compose --profile models up -d`。

### SQLite 轻量部署（实验性）

个人或小团队单机使用，可不装 PostgreSQL：

```bash
cp .env.example .env    # 替换其中的密钥与 MODEL_API_KEY
docker compose -f compose.sqlite.yaml up -d
```

PostgreSQL 与 SQLite 的取舍、备份方式与非 Compose 启动说明见 [部署参考](https://bce-doc.wxnext.top/#/selfhost)。

### 接入客户端

将客户端指向你的 BCE 部署地址，首次检索会自动完成上传与索引。完整接入教程见 **[BCE 文档中心](https://bce-doc.wxnext.top/)**：

| 接入方式 | 适用场景 | 文档 |
| :--- | :--- | :--- |
| **MCP（`bce-tool`）** | 常驻 IDE / 智能体会话（Cursor、Claude Code、Codex、Zed 等） | [配置 MCP](https://bce-doc.wxnext.top/#/mcp) |
| **Agent Skill** | 基于 [`skills/bce/SKILL.md`](skills/bce/SKILL.md) 按需一次性命令行检索，无需常驻进程 | [配置 Skill](https://bce-doc.wxnext.top/#/skill) |
| **生态插件** | DeepSeek Harness（`dsh-bce`）、EnsoCode、Paseo 等平台一键提示增强 | [生态插件](https://bce-doc.wxnext.top/#/plugins) |
| **云端项目（HTTP）** | CI 推送或远程 Git 同步仓库，通过 `project_id` 与受限令牌（`bcek_`）调用 | [云端项目](https://bce-doc.wxnext.top/#/cloud-projects) |
| **配置管理 MCP（`/mcp`）** | 让管理员的 Agent 通过 Streamable HTTP 查看、对比调优并修改检索配置 | [配置管理 MCP](https://bce-doc.wxnext.top/#/config-mcp) |

---

<p align="center" id="模型配置">
  <img src=".github/assets/readme/zh/section-04-models.svg" width="100%" alt="04 模型与云端项目：兼容云端模型、私有权重与云端快照。" />
</p>

### 模型配置方案

全部模型通路均可在 **管理后台 → 系统设置 → 模型服务** 实时修改（支持各角色 JSON 参数覆盖、多 Key 轮询与加密存储）；不配模型时仍可走词法 + 结构两路检索。

| 方案 | 嵌入与重排 | 提示增强与代码摘要 | 文档 |
| :--- | :--- | :--- | :--- |
| **开箱默认（硅基流动）** | `Qwen3-Embedding-8B` + `Qwen3-Reranker-8B` | `Qwen3.5-9B` + `Qwen3-8B`（共用一个 `MODEL_API_KEY`） | [模型配置](https://bce-doc.wxnext.top/#/selfhost-models) |
| **推荐云端配置** | Voyage AI `voyage-code-4` + `rerank-3` | OpenRouter `gemini-4-hydrogen` + `deepseek-v4.1-flash-1017` | [模型配置](https://bce-doc.wxnext.top/#/selfhost-models) |
| **本地自部署** | [**ModaLeap/Canto-0.6B**](https://huggingface.co/ModaLeap/Canto-0.6B)（Apache-2.0，单模型 0.6B 双用） | 可选本地或云端 LLM | [本地模型 Canto](https://bce-doc.wxnext.top/#/selfhost-canto) |

### 云端项目（实验性）

默认关闭（在 **管理后台 → 系统设置 → 常规** 开启）。将版本化代码快照托管在服务端，供任意 Agent 直接通过 HTTP（`POST /agents/codebase-retrieval`）或 CLI 免 clone 检索：

- **推送同步（`Push`）** – 在 CI 或本地运行 `bce-agent` 增量上传并原子发布，服务端不存任何 Git 凭证。
- **远程仓库（`Git`）** – 配置仓库地址，经 SSRF 过滤代理受控浅克隆，支持手动、定时与 Webhook 触发。

CI 工作流、CLI/HTTP 示例与令牌权限划分见 [云端项目文档](https://bce-doc.wxnext.top/#/cloud-projects)。

---

<p align="center" id="配置项">
  <img src=".github/assets/readme/zh/section-05-config.svg" width="100%" alt="05 配置与开发：无独立向量库，按需开启能力。" />
</p>

### 核心环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `BCE_DATABASE_URL` | 空 | PostgreSQL 连接 URL 或 `sqlite:///data/bce.db`（实验性）；留空使用内存存储 |
| `BCE_ENCRYPTION_KEY` | 空 | AES-256-GCM 加密密钥（使用 PostgreSQL 或 SQLite 时必填） |
| `BOOTSTRAP_ADMIN_PASSWORD` | 自动生成 | 首个管理员密码（用户名 `BOOTSTRAP_ADMIN_USERNAME` 默认 `admin`） |
| `MODEL_API_KEY` | 空 | 模型通路共享 Bearer Key（可选；本地服务忽略） |
| `BCE_REDIS_ADDR` | 空 | 可选 Redis 地址（`host:port`），用于限流、加密检索缓存与注册验证码 |

完整环境变量（Redis、进程内缓存上限、模型端点、OAuth / LinuxDo、通行密钥、SMTP / Turnstile、模型密钥加密、余额通知与远程 Git 策略）见 [`.env.example`](.env.example)、[部署参考](https://bce-doc.wxnext.top/#/selfhost) 与 [检索调优](https://bce-doc.wxnext.top/#/selfhost-tuning)。

### 本地开发与构建

```bash
# 构建嵌入式前端并本地启动（未设置 BCE_DATABASE_URL 时使用内存存储）
npm install --prefix ui && npm run build --prefix ui
BOOTSTRAP_ADMIN_PASSWORD=development-admin-password DEMO_DATA=true go run ./cmd/server

# 运行测试
go test ./...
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
