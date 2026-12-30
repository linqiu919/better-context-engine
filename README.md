<p align="right">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img src=".github/assets/readme/en/hero.svg" width="100%" alt="Better Context Engine — self-hostable code context engine in Go with real-time AST chunking, three-way hybrid recall (BM25, AST/path structure, pgvector), and cross-encoder reranking within a 5-second budget." />
</p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26" /></a>
  <a href="https://hub.docker.com/r/bifang1199/better-context-engine"><img src="https://img.shields.io/badge/docker-bifang1199%2Fbetter--context--engine-2496ED?logo=docker&logoColor=white" alt="Docker" /></a>
  <a href="#quick-start"><img src="https://img.shields.io/badge/PostgreSQL-pgvector-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL pgvector" /></a>
  <a href="https://huggingface.co/ModaLeap/Canto-0.6B"><img src="https://img.shields.io/badge/Hugging%20Face-Canto--0.6B-FFD21E?logo=huggingface&logoColor=000" alt="Hugging Face Canto-0.6B" /></a>
  <a href="#license"><img src="https://img.shields.io/badge/license-PolyForm%20NC%201.0-2BB8B2" alt="PolyForm NC 1.0" /></a>
  <a href="https://t.me/+b4fj3lJZBuEyZjQ9"><img src="https://img.shields.io/badge/Telegram-group-26A5E4?logo=telegram&logoColor=white" alt="Telegram group" /></a>
</p>

<p align="center">
  <sub><a href="https://bce-doc.wxnext.top">Docs</a> · <a href="https://github.com/linqiu919/bce-tool-rs">bce-tool (MCP / CLI)</a> · Friends · <a href="https://linux.do">🐧 LinuxDO</a></sub>
</p>

Better Context Engine (BCE) is a single-binary code context engine written in Go. It indexes codebases in real time and delivers relevant, curated code fragments to AI coding assistants within a **5-second latency budget** — requiring only **PostgreSQL (with pgvector)** and one model endpoint (or, for personal use, a single SQLite file — experimental), with no separate vector database or message queue.

> [!NOTE]
> Uploaded source is encrypted at rest with **AES-256-GCM**. Blobs are content-addressed (`sha256(path+content)`) and deduplicated across users, branches, and worktrees so sibling branches only cost their diff.

---

<p align="center" id="screenshots">
  <img src=".github/assets/readme/en/section-01-proof.svg" width="100%" alt="01 In practice: inspect every fragment before trusting it." />
</p>

BCE ships an embedded console (`go:embed`, English & Chinese, light & dark themes) where you can inspect why each snippet was recalled, monitor project index health, and tune models live without redeploying.

| Search inspect (fragment attribution & eval cases) | My projects & index inspector |
| :---: | :---: |
| ![Search inspect](.github/assets/bce-search.png) | ![My projects](.github/assets/bce-projects.png) |

<p align="center">
  <img src=".github/assets/bce-admin-settings.png" alt="System settings — embedding, reranking and language model configuration" width="100%" />
</p>

<details>
<summary><b>More console screenshots (workspace &amp; admin console — 11 views)</b></summary>

<br />

**Workspace**

| Overview | MCP usage |
| :---: | :---: |
| ![Overview](.github/assets/bce-overview.png) | ![MCP usage](.github/assets/bce-mcp-usage.png) |

| MCP client setup | Agent Skill setup |
| :---: | :---: |
| ![MCP client](.github/assets/bce-mcp.png) | ![Agent Skill](.github/assets/bce-skill.png) |

<p align="center">
  <img src=".github/assets/bce-account.png" alt="Account settings" width="100%" />
</p>

**Admin console**

| User management | Analytics |
| :---: | :---: |
| ![User management](.github/assets/bce-admin-users.png) | ![Analytics](.github/assets/bce-admin-analytics.png) |

| All projects | MCP management |
| :---: | :---: |
| ![All projects](.github/assets/bce-admin-projects.png) | ![MCP management](.github/assets/bce-admin-mcp.png) |

| Quota &amp; rate limits | Announcements | Audit log |
| :---: | :---: | :---: |
| ![Quota & rate limits](.github/assets/bce-admin-quota.png) | ![Announcements](.github/assets/bce-admin-announcements.png) | ![Audit log](.github/assets/bce-admin-audit.png) |

</details>

---

<p align="center" id="how-it-works">
  <img src=".github/assets/readme/en/section-02-capabilities.svg" width="100%" alt="02 Mechanism and capabilities: three-way recall inside a five-second budget." />
</p>

<p align="center">
  <img src=".github/assets/readme/en/architecture.svg" width="100%" alt="BCE two-lane architecture: real-time delta upload with AES-256-GCM encryption and tree-sitter AST chunking, plus a 5-second budgeted three-way retrieval pipeline (BM25, AST/path structure, pgvector 1-bit coarse search) fused by RRF and cross-encoder reranking." />
</p>

1. **Delta ingest** – clients probe `/blobs/missing` or sync via `/checkpoint-blobs`, uploading only unseen files; AST chunks are written immediately so the workspace is searchable right away while vectors backfill in the background.
2. **Three-way parallel recall** – BM25 lexical search (bounded in-memory TF cache, `camelCase`/`snake_case` splitting) + path/AST symbol structural scoring + `pgvector` semantic scoring (1-bit binary-quantized coarse screening enabled by default), fused via RRF with live-tunable channel weights (see [Retrieval tuning](https://bce-doc.wxnext.top/#/selfhost-tuning)).
3. **Rerank, curate & broad fallback** – cross-encoder reranking followed by per-file caps, adjacent-fragment merging, and small-fragment expansion; weak first-pass matches automatically switch to broad mode (LLM sub-query decomposition, manifest priors, skeleton excerpts).

> [!IMPORTANT]
> Every retrieval runs under a unified **5-second budget**. Optional model stages (query expansion, reranking, inline embedding) degrade independently with cooldowns rather than failing the request, so lexical and structural search stay available even without a model key.

### Core capabilities

- **Retrieval & caching** – RRF hybrid recall, cross-encoder reranking, stateless `path_prefix`/`exclude_paths` filters, `<more_candidates>` truncated-hit clues, single-flight coalescing, and optional encrypted Redis result caching.
- **Indexing & lifecycle** – tree-sitter AST chunking (8 language grammars, method-level, regex/window fallback), model-isolated vector storage with automatic backfill on model switch, and configurable idle project cleanup.
- **Access & security** – ace-tool-rs-compatible endpoints (`/blobs/missing`, `/batch-upload`, `/checkpoint-blobs`, `/agents/codebase-retrieval`, `/prompt-enhancer`), personal (`bce_`) and scoped (`bcek_`) tokens stored as SHA-256, per-user quotas, email-code sign-up (Turnstile), OAuth / LinuxDo, Argon2id, passkeys, CSRF, RBAC, and audit log.
- **Stack & ecosystem** – Go 1.26 (CGO, tree-sitter) + embedded React 17 console · PostgreSQL 16 + pgvector or SQLite (experimental), optional Redis · multi-arch Docker image (`amd64` / `arm64`, port `18181`) · [bce-tool](https://github.com/linqiu919/bce-tool-rs) (MCP / CLI) and [ecosystem plugins](https://bce-doc.wxnext.top/#/plugins).

---

<p align="center" id="quick-start">
  <img src=".github/assets/readme/en/section-03-quickstart.svg" width="100%" alt="03 Quick start and clients: deploy in one command, connect any agent." />
</p>

### Docker Compose (recommended)

```bash
cp .env.example .env    # replace secrets and MODEL_API_KEY
docker compose up -d
```

Open [http://localhost:18181](http://localhost:18181) and sign in as `admin` (`BOOTSTRAP_ADMIN_PASSWORD` from `.env`). To also start local Ollama: `docker compose --profile models up -d`.

### SQLite, single-container (experimental)

For personal or small-team single-machine use without PostgreSQL:

```bash
cp .env.example .env    # replace secrets and MODEL_API_KEY
docker compose -f compose.sqlite.yaml up -d
```

See the [Deployment guide](https://bce-doc.wxnext.top/#/selfhost) for PostgreSQL vs. SQLite trade-offs, backup notes, and standalone setup.

### Connecting a client

Point your client at your BCE deployment — the first retrieval automatically uploads and indexes the workspace. Full setup guides live in the **[documentation site](https://bce-doc.wxnext.top/)**:

| Integration | Best for | Guide |
| :--- | :--- | :--- |
| **MCP (`bce-tool`)** | Persistent IDE / agent sessions (Cursor, Claude Code, Codex, Zed, etc.) | [MCP setup](https://bce-doc.wxnext.top/#/mcp) |
| **Agent Skill** | On-demand one-shot CLI search via [`skills/bce/SKILL.md`](skills/bce/SKILL.md), no resident process | [Skill setup](https://bce-doc.wxnext.top/#/skill) |
| **Ecosystem plugins** | One-click prompt enhancement for DeepSeek Harness (`dsh-bce`), EnsoCode, Paseo, etc. | [Plugins](https://bce-doc.wxnext.top/#/plugins) |
| **Cloud projects (HTTP)** | Querying CI-pushed or Git-synced repos via `project_id` with scoped `bcek_` tokens | [Cloud projects](https://bce-doc.wxnext.top/#/cloud-projects) |
| **Config MCP (`/mcp`)** | Letting an admin agent inspect, A/B-tune, and update retrieval settings over Streamable HTTP | [Config MCP](https://bce-doc.wxnext.top/#/config-mcp) |

---

<p align="center" id="model-configuration">
  <img src=".github/assets/readme/en/section-04-models.svg" width="100%" alt="04 Models and cloud projects: cloud APIs, self-hosted weights, or CI snapshots." />
</p>

### Model presets

All model paths can be changed live from **Admin → System settings → Model services** (including per-role JSON parameter overrides, multi-key rotation, and encrypted key storage). Without any model configured, BCE still runs lexical + structural retrieval.

| Preset | Embedding & Reranker | Enhancer & Summaries | Guide |
| :--- | :--- | :--- | :--- |
| **Out-of-the-box (SiliconFlow)** | `Qwen3-Embedding-8B` + `Qwen3-Reranker-8B` | `Qwen3.5-9B` + `Qwen3-8B` (single `MODEL_API_KEY`) | [Model configuration](https://bce-doc.wxnext.top/#/selfhost-models) |
| **Recommended cloud** | Voyage AI `voyage-code-4` + `rerank-3` | OpenRouter `gemini-4-hydrogen` + `deepseek-v4.1-flash-1017` | [Model configuration](https://bce-doc.wxnext.top/#/selfhost-models) |
| **Self-hosted local** | [**ModaLeap/Canto-0.6B**](https://huggingface.co/ModaLeap/Canto-0.6B) (Apache-2.0, 0.6B dual-use) | Optional local or cloud LLM | [Local model Canto](https://bce-doc.wxnext.top/#/selfhost-canto) |

### Cloud projects (Experimental)

Disabled by default (enable under **Admin → System settings → General**). Host versioned snapshots on BCE so any agent can query repositories over HTTP (`POST /agents/codebase-retrieval`) or CLI without cloning locally:

- **Push sync (`Push`)** – run `bce-agent` in CI or locally to upload deltas and publish atomically with no Git credentials stored on the server.
- **Remote Git (`Git`)** – point BCE at a repository URL for manual, scheduled, or webhook-triggered shallow clones through an SSRF-filtering loopback proxy.

See the [Cloud projects guide](https://bce-doc.wxnext.top/#/cloud-projects) for CI workflows, CLI/HTTP examples, and token scoping.

---

<p align="center" id="configuration">
  <img src=".github/assets/readme/en/section-05-config.svg" width="100%" alt="05 Configuration and development: No separate vector DB, minimal knobs." />
</p>

### Essential environment variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `BCE_DATABASE_URL` | empty | PostgreSQL URL or `sqlite:///data/bce.db` (experimental); empty uses in-memory store |
| `BCE_ENCRYPTION_KEY` | empty | AES-256-GCM key for source & cache encryption (required with PostgreSQL / SQLite) |
| `BOOTSTRAP_ADMIN_PASSWORD` | generated | First administrator password (`BOOTSTRAP_ADMIN_USERNAME` defaults to `admin`) |
| `MODEL_API_KEY` | empty | Shared Bearer key for model endpoints (optional; ignored by local servers) |
| `BCE_REDIS_ADDR` | empty | Optional Redis `host:port` for rate limits, encrypted retrieval cache, and sign-up codes |

For the full list of variables (Redis, in-process cache budgets, model endpoints, OAuth / LinuxDo, passkeys, SMTP / Turnstile, key encryption, notifications, and remote Git policies), see [`.env.example`](.env.example), the [Deployment guide](https://bce-doc.wxnext.top/#/selfhost), and [Retrieval tuning](https://bce-doc.wxnext.top/#/selfhost-tuning).

### Local development

```bash
# Build embedded console and start locally (empty BCE_DATABASE_URL uses in-memory store)
npm install --prefix ui && npm run build --prefix ui
BOOTSTRAP_ADMIN_PASSWORD=development-admin-password DEMO_DATA=true go run ./cmd/server

# Run tests
go test ./...
```

The production Docker image builds the React console first, embeds it into `bce-server` (compiled with CGO for tree-sitter), and ships `bce-agent` alongside it.

---

### Star History

<p align="center">
  <a href="https://www.star-history.com/?repos=linqiu919%2Fbetter-context-engine&type=date&legend=top-left">
    <img src="https://api.star-history.com/image?repos=linqiu919/better-context-engine&type=date&legend=top-left" alt="Star History Chart" />
  </a>
</p>

### Support

If you find BCE helpful, feel free to buy the author a coffee via WeChat:

<p align="center">
  <img src=".github/assets/wechat-sponsor.jpg" width="240" alt="WeChat Sponsor QR Code" />
</p>

### License

[PolyForm Noncommercial 1.0.0](LICENSE) — free for personal and noncommercial use (research, study, hobby projects, nonprofits, education).

> [!WARNING]
> **Commercial use requires a separate license.** Please open an issue or contact [@linqiu919](https://github.com/linqiu919).
