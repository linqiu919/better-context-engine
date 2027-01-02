<p align="right">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center">
  <img src=".github/assets/readme/zh/hero.svg" width="100%" alt="Better Context Everywhere — 统一管理团队的开发规则、项目记忆与代码上下文，供所有编码工具共用，可自部署。" />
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

Better Context Everywhere（BCE）统一管理团队的开发规则、项目记忆与代码上下文，供 Claude Code、Codex、Cursor 等编码工具共用。规则和记忆只需维护一份，更换工具、会话或成员后依然有效。

| 能力 | 说明 |
| :--- | :--- |
| **规则统一** | 分公司、团队、项目和个人四级，智能体只会收到与当前任务相关的规则。智能体为团队提出的规则先存为草稿，由有权限的人员发布后生效 |
| **记忆可信** | 只保存代码无法体现的决策、约定与已知问题，并标明由谁确认。流程和命令须经人工确认；关联的代码改动后，未经人工确认的记忆不再自动提供 |
| **跨工具共用** | 支持 MCP 的编码工具均可接入，无需在每个工具和仓库中重复配置 |
| **团队与审计** | 角色权限、公司账号登录、离职交接与操作记录 |

> [!WARNING]
> 规则有助于智能体按要求工作，但无法保证始终遵守。涉及安全与合规的要求，仍应通过代码检查、CI 和权限控制来保障。

服务端是以 Go 编写的单个程序，仅依赖 **PostgreSQL（含 pgvector）** 与一个模型端点（个人使用也可换成 SQLite 单文件，实验性），无需独立向量数据库或消息队列。

> [!NOTE]
> 上传的源码以 **AES-256-GCM** 加密落库。blob 按内容寻址（`sha256(path+content)`）跨用户去重，同一仓库的兄弟分支与 worktree 仅按差异占用存储。

---

<p align="center" id="界面预览">
  <img src=".github/assets/readme/zh/section-01-proof.svg" width="100%" alt="01 控制台：规则、记忆与检索，一处管理。" />
</p>

BCE 内置控制台（`go:embed` 嵌入，支持中英双语与明暗主题），用于管理规则、记忆、团队与项目，也可查看检索依据、排查索引状态，并实时调整模型与检索参数，无需重新发版。

| 开发规则 | 项目记忆 |
| :---: | :---: |
| ![开发规则](.github/assets/bce-rules.png) | ![项目记忆](.github/assets/bce-memory.png) |

<p align="center">
  <img src=".github/assets/bce-search.png" alt="检索测试 — 查看实际返回给智能体的代码片段与耗时" width="100%" />
</p>

<details>
<summary><b>展开其余控制台截图（共 10 张）</b></summary>

<br />

**工作区**

| 团队概览 | 项目与检索活跃度 |
| :---: | :---: |
| ![团队概览](.github/assets/bce-overview.png) | ![项目与检索活跃度](.github/assets/bce-projects.png) |

| 成员管理 | 用量明细 |
| :---: | :---: |
| ![成员管理](.github/assets/bce-members.png) | ![用量明细](.github/assets/bce-mcp-usage.png) |

**平台管理**

| 模型服务 | 用户管理 |
| :---: | :---: |
| ![模型服务](.github/assets/bce-admin-settings.png) | ![用户管理](.github/assets/bce-admin-users.png) |

| 运行监控 | 审计日志 |
| :---: | :---: |
| ![运行监控](.github/assets/bce-admin-analytics.png) | ![审计日志](.github/assets/bce-admin-audit.png) |

**接入方式**

| MCP 客户端 | Agent Skill |
| :---: | :---: |
| ![MCP 客户端](.github/assets/bce-mcp.png) | ![Agent Skill](.github/assets/bce-skill.png) |

</details>

---

<p align="center" id="规则与记忆">
  <img src=".github/assets/readme/zh/section-02-governance.svg" width="100%" alt="02 规则、记忆与团队：维护一份，所有智能体共用。" />
</p>

### 开发规则

公司、团队、项目或个人的开发规范保存为规则后，智能体检索代码和修改文件前会自动获取与任务相符的内容。

- **适用范围** – 分公司、团队、项目、个人四级，并区分「必须」与「建议」。相互冲突时以「必须」为准；同为「建议」时，范围更具体的优先。
- **适用条件** – 每次、按场景、按文件（如 `migrations/**`）或手动。规则总长度超出限制时，其余规则只提供标题，避免占用过多上下文。
- **导入已有规范** – 支持粘贴内容、上传 Markdown、纯文本或 Word 文档，或选用项目中已有的 `AGENTS.md`、`CLAUDE.md`。拆分后逐条核对，确认后生效。
- **在对话中维护** – 告诉智能体「以后提交信息都用英文写」，即可保存为规则。个人和自己项目的规则立即生效；团队和公司的规则先存为草稿，由有权限的人员发布。

### 项目记忆

记忆用于保存代码本身无法体现的信息，在执行相关任务时提供给智能体。内容宜少而准，不追求数量。

| 类型 | 示例 |
| :--- | :--- |
| 决定 | 支付重试放在独立队列，因为共用队列时会被对账任务拖慢 |
| 约定 | 日志中不输出完整卡号 |
| 踩坑 | 对账文件凌晨两点才生成，提前读取会得到空文件 |
| 流程 | 发版前先停止对账定时器 |

- **与代码关联** – 每条记忆写明原因，并可关联最多 5 处代码。关联的代码改动后，记忆会标明需要核对；未经人工确认的，不再自动提供。
- **由人确认** – 流程类以及含命令或网址的记忆，须经本人确认后使用；团队记忆由人分享和确认。智能体核对不等同于人工确认。
- **保持精简** – 智能体保存的个人记忆 90 天内未再次核对或确认时自动归档。AI 整理会找出重复、矛盾和过时的内容，仅提供建议，是否采用由你决定。
- **导入与导出** – 可导入 Claude Code 在本机保存的记忆，也可将已确认的记忆导出为 `AGENTS.md`，供未接入 BCE 的工具读取。

### 团队与企业

- **团队空间** – 成员共用规则、记忆、代码仓库与云端项目，角色分为所有者、管理员和成员。添加团队仓库后，成员在本机打开同一仓库即自动生效，无需逐人设置。
- **公司账号登录** – 接入公司的 OAuth2 / OpenID Connect 系统后，可让新账号自动加入指定团队，并对管理员以外的用户关闭其他登录方式。
- **离职交接** – 禁用账号后个人令牌随即失效，可为其负责的团队指定新的所有者，并将个人云端项目转给团队；分享给团队的记忆继续保留。
- **操作审计** – 记录登录、成员变动、规则与设置修改，以及服务端发出的每次模型请求，支持筛选与导出。

详细说明见 [开发规则](https://bce-doc.wxnext.top/#/rules)、[项目记忆](https://bce-doc.wxnext.top/#/memories) 与 [团队](https://bce-doc.wxnext.top/#/teams)。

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
| **生态插件** | 在 DeepSeek Harness（`dsh-bce`）、EnsoCode、Paseo 等客户端的输入框中使用 BCE | [生态插件](https://bce-doc.wxnext.top/#/plugins) |
| **云端项目（HTTP）** | CI 推送或远程 Git 同步仓库，通过 `project_id` 与受限令牌（`bcek_`）调用 | [云端项目](https://bce-doc.wxnext.top/#/cloud-projects) |
| **配置管理 MCP（`/mcp`）** | 让管理员的智能体通过 Streamable HTTP 查看、对比调优并修改检索配置 | [配置管理 MCP](https://bce-doc.wxnext.top/#/config-mcp) |

### 建立规则与记忆

客户端接入后，代码检索即可使用。规则与记忆可以从已有内容开始：

1. **导入规则** – 在控制台「规则」页面点击「导入规则」，选用现有的规范文档。
2. **导入记忆** – 使用 Claude Code 的，在项目目录中运行以下命令，选择要保留的条目，再到控制台确认：

   ```bash
   npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" --import-memory
   ```

3. **开启团队** – 多人使用时，在「设置 → 基础设置 → 使用方式」中开启团队，再邀请成员并添加团队仓库。

> [!NOTE]
> 规则、记忆与团队需要引擎 `v0.6.0` 和客户端 `bce-tool v0.1.0`。

---

<p align="center" id="工作原理">
  <img src=".github/assets/readme/zh/section-04-retrieval.svg" width="100%" alt="04 代码检索：三路并行召回，限时 5 秒。" />
</p>

<p align="center">
  <img src=".github/assets/readme/zh/architecture.svg" width="100%" alt="BCE 实时增量索引与 5 秒预算三路检索架构图：上方为增量探测、AES-256-GCM 加密、AST 分块与后台异步补嵌；下方为 BM25、AST/路径结构与 pgvector 1-bit 粗筛三路并行召回、RRF 融合与重排精选。" />
</p>

检索结果会附上与问题相关的规则和记忆。代码部分的处理过程如下：

1. **实时增量入库** – 客户端通过 `/blobs/missing` 或 `/checkpoint-blobs` 仅上传差异文件；入库即写入 AST 分块，项目立即可查，向量在后台异步补齐。
2. **三路并行召回** – BM25 词法（内存词频缓存，支持 `camelCase`/`snake_case` 拆分）+ 路径/AST 符号结构打分 + `pgvector` 语义打分（默认开启 1-bit 二值量化粗筛），经 RRF 融合并支持在线调整各路权重（详见 [检索调优](https://bce-doc.wxnext.top/#/selfhost-tuning)）。
3. **重排精选与宽泛兜底** – 交叉编码器重排后做单文件上限控制、相邻片段合并与小片段扩展；首轮匹配偏弱时自动切入宽泛模式（LLM 子查询分解、清单先验、骨架化摘录）。

> [!IMPORTANT]
> 每次检索受统一的 **5 秒总预算**约束。词扩展、重排、内联补嵌等模型环节均支持独立冷却降级而不让请求失败；即便未配置任何模型，词法与结构两路依然始终可用。

### 检索与索引

- **检索与缓存** – RRF 三路融合、交叉编码器重排、无状态 `path_prefix`/`exclude_paths` 路径过滤、输出尾 `<more_candidates>` 截断候选线索、并发请求合并（single-flight），可选加密 Redis 检索缓存。
- **索引与生命周期** – tree-sitter AST 结构分块（8 种语言方法级 grammar，正则与滑窗兜底）、按模型 ID 隔离向量且换模型自动补嵌、可配置的闲置项目自动清理。

---

<p align="center" id="模型配置">
  <img src=".github/assets/readme/zh/section-05-models.svg" width="100%" alt="05 模型与云端项目：兼容云端模型、私有权重与云端快照。" />
</p>

### 模型配置方案

全部模型通路均可在 **控制台 → 设置 → 模型服务** 实时修改（支持各角色 JSON 参数覆盖、多 Key 轮询与加密存储）；不配模型时仍可走词法 + 结构两路检索。

| 方案 | 嵌入与重排 | 提示增强与代码摘要 | 文档 |
| :--- | :--- | :--- | :--- |
| **开箱默认（硅基流动）** | `Qwen3-Embedding-8B` + `Qwen3-Reranker-8B` | `Qwen3.5-9B` + `Qwen3-8B`（共用一个 `MODEL_API_KEY`） | [模型配置](https://bce-doc.wxnext.top/#/selfhost-models) |
| **推荐云端配置** | Voyage AI `voyage-code-4` + `rerank-3` | OpenRouter `gemini-4-hydrogen` + `deepseek-v4.1-flash-1017` | [模型配置](https://bce-doc.wxnext.top/#/selfhost-models) |
| **本地自部署** | [**ModaLeap/Canto-0.6B**](https://huggingface.co/ModaLeap/Canto-0.6B)（Apache-2.0，单模型 0.6B 双用） | 可选本地或云端 LLM | [本地模型 Canto](https://bce-doc.wxnext.top/#/selfhost-canto) |

「AI 整理」和导入规则时拆分长文档使用单独的「整理模型」，默认沿用语言模型的服务，也可指向公司内网的模型。未配置时，导入规则按标题拆分，「AI 整理」不可用。

### 云端项目（实验性）

默认关闭（在 **控制台 → 设置 → 基础设置** 开启）。将版本化代码快照托管在服务端，供任意智能体直接通过 HTTP（`POST /agents/codebase-retrieval`）或 CLI 免 clone 检索：

- **推送同步（`Push`）** – 在 CI 或本地运行 `bce-agent` 增量上传并原子发布，服务端不存任何 Git 凭证。
- **远程仓库（`Git`）** – 配置仓库地址，经 SSRF 过滤代理受控浅克隆，支持手动、定时与 Webhook 触发。

CI 工作流、CLI/HTTP 示例与令牌权限划分见 [云端项目文档](https://bce-doc.wxnext.top/#/cloud-projects)。

---

<p align="center" id="配置项">
  <img src=".github/assets/readme/zh/section-06-config.svg" width="100%" alt="06 配置与开发：无独立向量库，按需开启能力。" />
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

### 安全与技术栈

- **接入与安全** – 兼容 ace-tool-rs 类客户端（`/blobs/missing`、`/batch-upload`、`/checkpoint-blobs`、`/agents/codebase-retrieval`、`/prompt-enhancer`），个人令牌（`bce_`）与受限访问令牌（`bcek_`）仅存 SHA-256，支持每用户额度、邮箱验证码注册（Turnstile）、OAuth / LinuxDo、Argon2id、通行密钥、CSRF、RBAC 与审计日志。
- **技术栈与生态** – Go 1.26（CGO，tree-sitter）+ 嵌入式 React 17 控制台 · PostgreSQL 16 + pgvector 或 SQLite（实验性），可选 Redis · 多架构镜像（`amd64` / `arm64`，端口 `18181`） · [bce-tool](https://github.com/linqiu919/bce-tool-rs)（MCP / CLI）与 [生态插件](https://bce-doc.wxnext.top/#/plugins)。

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
