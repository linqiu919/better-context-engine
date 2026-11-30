<div align="center">

<img src=".github/assets/bce-logo.png" alt="Better Context Engine" width="128" />

# Better Context Engine

**更好的上下文，更好的代码。**

可自部署的代码上下文引擎：实时索引，三路召回加重排，5 秒内把相关代码片段交给 AI 编程助手。

[![Go](https://img.shields.io/badge/go-1.26-00ADD8?logo=go&logoColor=white)](go.mod) [![Docker](https://img.shields.io/badge/docker-bifang1199%2Fbetter--context--engine-2496ED?logo=docker&logoColor=white)](https://hub.docker.com/r/bifang1199/better-context-engine) [![PostgreSQL](https://img.shields.io/badge/PostgreSQL-pgvector-4169E1?logo=postgresql&logoColor=white)](#快速开始) [![License](https://img.shields.io/badge/license-PolyForm%20NC%201.0-2BB8B2)](#许可证)

[English](README.md) · 简体中文

<sub>友链 · <a href="https://linux.do">🐧 LinuxDO</a></sub>

[特性](#特性) · [工作原理](#工作原理) · [界面预览](#界面预览) · [模型配置](#模型配置) · [快速开始](#快速开始) · [接入方式](#接入方式) · [配置项](#配置项)

</div>

---

Better Context Engine（BCE）以 Go 编写，实时索引代码库，在 5 秒延迟预算内为 AI 编程助手返回上下文。只依赖 PostgreSQL（含 pgvector）与一个模型端点，无需独立向量数据库和消息队列。

> [!NOTE]
> 上传的源码以 AES-256-GCM 加密落库。blob 按内容寻址去重，同一仓库的分支与 worktree 只按差异占用存储。

<div align="center">
  <img src=".github/assets/bce-landing.png" alt="首页" width="100%" />
</div>

## 特性

**检索**

- **三路召回** – BM25 词法（持久化倒排索引，camelCase/snake_case 拆分）+ 路径/符号结构打分 + 语义向量，RRF 融合。
- **重排与精选** – 交叉编码器重排，再做每文件上限、相邻片段合并、小片段扩展。
- **始终可用** – 语义打分经 pgvector 在库内完成；各模型通路独立冷却降级，词法/结构两路始终可用。
- **请求合并与缓存** – 并发的相同请求合并为一次执行；配置 Redis 后，同一快照下的相同问题还可直接命中缓存。

**索引**

- **AST 分块** – tree-sitter 结构分块（8 种语言 grammar，方法级），正则、滑窗两级兜底。
- **内容寻址** – `sha256(path+content)` blob + 不可变快照 + 确定性 checkpoint ID，跨用户去重。
- **模型隔离** – 向量按模型 ID 存储，切换模型后缺失向量自动补嵌。
- **闲置清理** – 项目超过设定天数未检索即自动清除索引数据（默认 60 天，用户可在账户设置中调整或关闭）。

**接入与安全**

- **检索端点** – `/blobs/missing`（探测缺失内容，只传差异）、`/batch-upload`、`/agents/codebase-retrieval`（未知 checkpoint 返回 `410`）、`/prompt-enhancer`，兼容 ace-tool-rs 类客户端。
- **令牌与配额** – 全局令牌 + 个人令牌（SHA-256 存储），按用户限 RPM、每日次数与存储上限。
- **注册与登录** – 邮箱验证码自助注册（Turnstile 人机校验、邮箱域名白名单）与 LinuxDo OAuth 登录；未配置对应变量时入口自动隐藏。
- **安全加固** – Argon2id 密码、CSRF 防护、RBAC、审计日志。

**控制台**

- **工作区** – 概览 / 我的项目 / 检索调试（片段归因、评测用例）/ MCP 用量 / 账户设置。
- **管理后台** – 用户管理 / 数据分析 / 全部项目 / MCP 管理 / 系统设置（模型与注册开关）/ 配额与限流 / 公告管理 / 审计日志。
- **单二进制** – 中英双语、明暗主题；前端经 `go:embed` 嵌入。

## 概览

| 项目 | 说明 |
| :--- | :--- |
| 服务端 | Go 1.26（CGO，tree-sitter）+ React 17 控制台 |
| 存储 | PostgreSQL 16 + pgvector；可选 Redis 用于限流与缓存 |
| 镜像 | [`bifang1199/better-context-engine`](https://hub.docker.com/r/bifang1199/better-context-engine)（amd64 / arm64） |
| 客户端 | [bce-tool](https://github.com/linqiu919/bce-tool-rs) MCP / CLI，或任意 ace-tool-rs 类客户端 |
| 生态 | [dsh-bce](https://github.com/linqiu919/dsh-bce) — DeepSeek Harness 一键提示增强插件 |
| 默认端口 | `18181` |

## 工作原理

```mermaid
sequenceDiagram
  participant C as bce-tool（MCP / CLI）
  participant S as BCE 服务端
  participant DB as PostgreSQL + pgvector
  participant M as 模型端点
  C->>S: /blobs/missing（探测内容哈希）
  C->>S: /batch-upload（只传差异）
  S->>DB: 加密 + AST 分块 + 倒排
  S-->>M: 嵌入（后台）
  C->>S: /agents/codebase-retrieval（checkpoint, query）
  S->>DB: BM25 + 结构 + 向量打分
  S->>M: 重排
  S-->>C: 精选上下文
```

1. 客户端对工作区计算哈希，只上传服务端尚未持有的 blob。
2. 入库时先写词法倒排，项目立即可检索；向量在后台补齐。
3. 检索融合词法、结构、语义三路召回，重排后精选片段输出。
4. 首轮匹配偏弱时进入宽泛模式：LLM 子查询分解、清单文件结构先验、骨架化摘录。

> [!IMPORTANT]
> 每次检索受 5 秒总预算约束；会超预算的环节（词扩展、重排、内联补嵌）降级而不让请求失败。

## 界面预览

| 索引概览 | 我的项目 |
| :---: | :---: |
| ![索引概览](.github/assets/bce-overview.png) | ![我的项目](.github/assets/bce-projects.png) |

| 检索调试 | MCP 用量 |
| :---: | :---: |
| ![检索调试](.github/assets/bce-search.png) | ![MCP 用量](.github/assets/bce-mcp-usage.png) |

<div align="center">
  <img src=".github/assets/bce-account.png" alt="账户设置" width="100%" />
</div>

## 模型配置

### 出厂默认

| 通路 | 默认模型 | 说明 |
| :--- | :--- | :--- |
| Embedding | `Qwen/Qwen3-Embedding-8B` | 4096 维 |
| 重排 | `Qwen/Qwen3-Reranker-8B` | Jina/Cohere 兼容 `/rerank` |
| 提示增强 | `Qwen/Qwen3.5-9B` | OpenAI chat 协议 |
| 代码摘要 | `Qwen/Qwen3-8B` | 与提示增强共用端点与 Key |

默认端点为硅基流动（`api.siliconflow.cn/v1`），一个 `MODEL_API_KEY` 覆盖全部模型通路；均可经环境变量或管理员控制台改为本地服务（ollama/vLLM）。不配模型时检索仅走词法/结构两路。

### 推荐配置（官方实例同款）

| 通路 | 模型 | 提供方 |
| :--- | :--- | :--- |
| Embedding | `voyage-code-4`（1024 维） | Voyage AI |
| 重排 | `rerank-3`（Top-K 50） | Voyage AI |
| 提示增强 | `google/gemini-4-hydrogen`（服务商顺序 `google-ai-studio,google-vertex`） | OpenRouter |
| 代码摘要 | `deepseek/deepseek-v4.1-flash-1017`（每轮预算 10 次） | OpenRouter |

Voyage 的代码专用模型在代码检索场景表现更好。嵌入与重排共用 `https://api.voyageai.com/v1` 端点和 Key，query/document 非对称经 `input_type` 自动处理。增强与摘要走独立提供方，在 **系统设置 → 检索配置** 中配置。

<details>
<summary><b>增强模型选型建议</b></summary>

- **同一个模型身兼数职** – 除 `/prompt-enhancer` 改写外，还负责检索中的中文词扩展、宽泛查询子查询分解；摘要模型与它共用同一地址和 Key（不能分属两个平台）。
- **准确优先于速度** – 增强的价值在于点出真正的问题所在（具体常量、条数、调用点），而不是罗列泛泛的排查方向。实测不少更快更便宜的模型会写出看似具体、实则偏离根因的改写，因此宁可慢一些也选更能点中根因的模型（官方实例的 `gemini-4-hydrogen` 单次模型耗时约 7–11s）。
- **摘要可以用更快更便宜的模型** – 摘要调用量大、只需一两句描述，对推理能力要求低；服务商顺序只是优先级（允许回退），摘要选非 Google 模型同样可用。
- **用"已知答案"的真实问题评测** – 多个问题、每个多跑几次，核对改写是否命中根因，而不只看是否引用了代码。
- **强制思考的模型也能用** – 经 OpenRouter 调用时默认关闭思考；若模型不允许关闭（如 Gemini 系列），服务端自动改用最低思考档重试一次。

</details>

## 快速开始

### Docker Compose（推荐）

```bash
cp .env.example .env    # 替换其中的密钥与 API Key
docker compose up -d
```

打开 [http://localhost:18181](http://localhost:18181)，用 `admin` 登录（密码为 `.env` 中的 `BOOTSTRAP_ADMIN_PASSWORD`）。

> [!TIP]
> 需要本地 ollama 时：`docker compose --profile models up -d`。

### 本地开发

```bash
npm install --prefix ui
npm run build --prefix ui

BOOTSTRAP_ADMIN_PASSWORD=development-admin-password \
DEMO_DATA=true \
go run ./cmd/server
```

未设置 `BCE_DATABASE_URL` 时使用内存存储。

## 接入方式

两种方式任选，服务地址都指向 BCE 部署地址；首次检索会自动上传并索引项目，无需手动导入。

- **MCP** – 在 MCP 客户端（Cursor、Claude Code 等）中配置 `bce-tool`（或任意 `ace-tool-rs` 类客户端）。
- **Agent Skill** – 把 [`skills/bce/SKILL.md`](skills/bce/SKILL.md) 放进智能体的 skills 目录，并设置 `BCE_BASE_URL`、`BCE_TOKEN` 两个环境变量；智能体按需以 `npx bce-tool --search` 一次性检索，无需常驻 MCP 进程。各智能体的安装目录见部署站点的 `/#skill` 页。

完整接入说明见[文档站](https://bce-doc.wxnext.top)。

| 令牌 | 格式 | 归属 |
| :--- | :--- | :--- |
| 全局令牌 | `ACE_TOKEN` | 共享，不受按用户配额限制 |
| 个人令牌 | `bce_...`（账户设置页生成） | 用量、配额与增强上下文归属调用用户 |

## 服务端 Git 托管

BCE 可在服务端通过 HTTP、HTTPS 或 SSH（scp 风格及 `ssh://`）同步 GitHub、GitLab 及自建仓库，Agent 无需本地源码即可检索。地址末尾的 `.git` 可选，无需配置域名或 IP 白名单。

1. 设置 `BCE_GIT_ENABLED=true`。
2. 在控制台的 **Git 管理** 中添加仓库并导入分支；HTTP(S) 可只填 PAT（用户名默认 `oauth2`），SSH 使用无口令私钥和地址中的用户名（默认 `git`）。
3. 手动同步，或设置每 5、15、60 分钟同步。首次同步完成后，复制仓库 ID，使用归属用户的**个人 ACE Token** 检索：

```bash
curl "$BCE_BASE_URL/agents/codebase-retrieval" \
  -H "Authorization: Bearer $BCE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"repository_id":"repo_example","information_request":"身份认证逻辑在哪里实现？","max_output_length":0}'
```

MCP 与 Git 项目各自独立，同名同分支也不会互相覆盖。同步失败时，上次发布的快照仍可检索。当前支持单数据库对应单个 BCE 服务实例；服务端需安装 Git 和 `openssh-client`，Docker 镜像已包含。

凭据配置、接口行为、资源限制与升级说明见 [Git 仓库使用指南](guides/git-repositories.zh-CN.md)。

## 配置项

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `BCE_ADDR` | `:18181` | HTTP 监听地址 |
| `BCE_DATABASE_URL` | 空 | PostgreSQL 连接 URL；留空使用内存存储 |
| `BCE_GIT_ENABLED` | `false` | 启用 Git 源管理与同步 |
| `BCE_GIT_TEMP_DIR` | 系统临时目录下 `bce-git` | Git 专属临时根目录，含持久 SSH `known_hosts` |
| `BCE_GIT_SYNC_CONCURRENCY` | `2` | 同时运行的同步任务上限，同一用户最多一个 |
| `BCE_GIT_SYNC_TIMEOUT` | `10m` | 单次同步超时，同时受 Git 读取器 10 分钟上限约束 |
| `ACE_TOKEN` | `development-token` | ACE 端点的全局 Bearer Token |
| `BCE_ENCRYPTION_KEY` | 空 | AES-256-GCM 源码加密密钥；使用 PostgreSQL 时必填 |
| `BOOTSTRAP_ADMIN_USERNAME` | `admin` | 首个管理员用户名 |
| `BOOTSTRAP_ADMIN_PASSWORD` | 自动生成 | 首个管理员密码；省略时生成值打印到日志 |
| `COOKIE_SECURE` | `false` | 部署在 HTTPS 之后时设为 `true` |
| `SESSION_TTL` | `24h` | 本地会话有效期 |
| `DEMO_DATA` | `true` | 播种演示仓库与开发者账户 |
| `MODEL_API_KEY` | 空 | 全部模型通路共享的 Bearer Key；本地服务忽略 |
| `EMBEDDING_PROVIDER` | `openai-compatible` | 可选 `ollama` / `openai-compatible` |
| `EMBEDDING_URL` | `https://api.siliconflow.cn/v1` | Embedding 服务端点 |
| `EMBEDDING_MODEL` | `Qwen/Qwen3-Embedding-8B` | 代码/查询嵌入模型 |
| `EMBEDDING_DIMENSIONS` | `4096` | 向量维度 |
| `RERANKER_MODEL` | `Qwen/Qwen3-Reranker-8B` | 交叉编码器重排模型（复用嵌入提供商的端点与 Key） |
| `RERANKER_TOP_K` | `24` | 送入重排的融合候选数量 |
| `ENHANCER_URL` | `https://api.siliconflow.cn/v1` | 提示增强 LLM 端点 |
| `ENHANCER_MODEL` | `Qwen/Qwen3.5-9B` | 提示增强模型，同时负责中文词扩展与宽泛查询子查询分解 |
| `SUMMARY_MODEL` | `Qwen/Qwen3-8B` | 代码摘要模型（共用增强端点与 Key）；设为 `none` 关闭 LLM 摘要 |
| `BCE_REDIS_ADDR` | 空 | 可选 Redis 地址（`host:port`），用于限流、检索缓存与注册验证码；留空则限流与验证码在进程内处理，不启用检索缓存 |
| `BCE_REDIS_PASSWORD` | 空 | Redis 密码 |
| `BCE_PUBLIC_URL` | 空 | 对外访问地址（如 `https://bce.example.com`），用于拼接 OAuth 回调地址 |
| `SMTP_HOST` / `SMTP_PORT` | `smtp.gmail.com` / `587` | 注册验证码发信服务器 |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | 空 | 发信账号；未配置时不开放邮箱注册 |
| `SMTP_FROM` | 同 `SMTP_USERNAME` | 发件人地址 |
| `TURNSTILE_SITE_KEY` / `TURNSTILE_SECRET_KEY` | 空 | Cloudflare Turnstile 注册人机校验 |
| `LINUXDO_CLIENT_ID` / `LINUXDO_CLIENT_SECRET` | 空 | LinuxDo Connect OAuth 登录；需同时配置 `BCE_PUBLIC_URL`，否则隐藏登录入口 |

## 开发

```bash
npm ci --prefix ui
npm run build --prefix ui
node --test ui/tests/contracts.test.mjs # Node.js 24+
go test ./...
# 可选：真实 PostgreSQL/pgvector 事务与并发测试，使用可丢弃的测试数据库
BCE_TEST_POSTGRES_URL='postgresql://user:password@localhost/bce_test?sslmode=disable' go test -race ./internal/store
```

生产容器先构建前端再嵌入服务端，同时包含 `bce-agent`；`bce-server` 因 tree-sitter AST 分块器以 CGO 编译。

## 许可证

[PolyForm Noncommercial 1.0.0](LICENSE)——个人与非商业用途免费（研究、学习、个人项目、公益组织、教育机构等）。

> [!WARNING]
> **商业用途需单独授权**，请提 issue 或联系 [@linqiu919](https://github.com/linqiu919) 洽谈商业许可。
