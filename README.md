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
2. **Three-way parallel recall** – BM25 lexical search (bounded in-memory TF cache, `camelCase`/`snake_case` splitting) + path/AST symbol structural scoring + `pgvector` semantic scoring (with 1-bit binary-quantized coarse screening enabled by default), fused via RRF. In **System settings → Search tuning**, adjust the BM25, structure and semantic weights (default `1:1:1`) or reset them together. For example, `1:1:2` doubles the semantic contribution. Non-negative decimals are allowed. Zero excludes a channel from fusion, at least one weight must be positive, and a query whose enabled channels return nothing falls back to `1:1:1`. Saving applies to subsequent searches without reindexing.
3. **Rerank, curate & broad fallback** – cross-encoder reranking followed by per-file caps, adjacent-fragment merging, and small-fragment expansion; weak first-pass matches automatically switch to broad mode (LLM sub-query decomposition, manifest priors, skeleton excerpts).

> [!IMPORTANT]
> Every retrieval runs under a unified **5-second budget**. Optional model stages (query expansion, reranking, inline embedding) degrade independently with cooldowns rather than failing the request, so lexical and structural search stay available even without a model key.

### Core capabilities

- **Retrieval & caching** – RRF hybrid recall, cross-encoder reranking, stateless `path_prefix`/`exclude_paths` filters, `<more_candidates>` truncated-hit clues, request single-flight coalescing, and optional Redis snapshot-level result caching.
- **Indexing & lifecycle** – tree-sitter AST chunking (8 language grammars, method-level, regex/window fallback), model-isolated vector storage with automatic backfill on model switch, and idle project cleanup (60 days by default; admins set the default for new accounts under "Quota & rate limits", and users can adjust or turn it off).
- **Access & security** – ace-tool-rs-compatible endpoints (`/blobs/missing`, `/batch-upload`, `/checkpoint-blobs`, `/agents/codebase-retrieval`, `/prompt-enhancer`), personal (`bce_`) and scoped access (`bcek_`) tokens stored as SHA-256, per-user RPM/daily/storage quotas, optional email-code sign-up (Turnstile, domain allowlist) & LinuxDo OAuth, Argon2id passwords, passkeys, CSRF protection, RBAC, and audit log.
- **Stack at a glance** – Go 1.26 (CGO, tree-sitter) + embedded React 17 console · PostgreSQL 16 + pgvector, or SQLite (experimental), with optional Redis · multi-arch Docker image (`amd64` / `arm64`, port `18181`) · ecosystem: [bce-tool](https://github.com/linqiu919/bce-tool-rs) (MCP / CLI) and [dsh-bce](https://github.com/linqiu919/dsh-bce) (DeepSeek Harness prompt enhancer).

---

<p align="center" id="quick-start">
  <img src=".github/assets/readme/en/section-03-quickstart.svg" width="100%" alt="03 Quick start and clients: deploy in one command, connect any agent." />
</p>

### Docker Compose (recommended)

```bash
cp .env.example .env    # replace secrets and MODEL_API_KEY
docker compose up -d
```

Open [http://localhost:18181](http://localhost:18181) and sign in as `admin` (password is `BOOTSTRAP_ADMIN_PASSWORD` from `.env`).

> [!TIP]
> To start a local Ollama alongside BCE: `docker compose --profile models up -d`.

### SQLite, single-container (experimental)

On one small machine, for yourself or a few people, BCE can run without PostgreSQL and keep everything in a single SQLite file:

```bash
cp .env.example .env    # replace secrets and MODEL_API_KEY
docker compose -f compose.sqlite.yaml up -d
```

| | PostgreSQL (default, recommended) | SQLite (experimental) |
| :--- | :--- | :--- |
| Best for | Teams, public instances, many repositories | One machine, personal or small-team use |
| Components | BCE + PostgreSQL (pgvector) | One BCE container |
| Retrieval | Full hybrid pipeline | Same pipeline; exact vector scores computed inside BCE |
| Limits | None in particular | One BCE process only, serialized writes, no network drives |

- **Enable it** with `BCE_DATABASE_URL=sqlite:///data/bce.db` (an absolute path follows the third slash). `BCE_ENCRYPTION_KEY` is required.
- **Back up** by stopping BCE and copying the whole data directory, including `bce.db-wal` and `bce.db-shm`. Do not copy just `bce.db` from a running server. Keep `BCE_ENCRYPTION_KEY` somewhere else: without it the stored source cannot be decrypted.
- **Switching backends** starts empty, as there is no migration tool. Clients upload and index again on their next retrieval; accounts and settings have to be set up again.

### Local development

```bash
npm install --prefix ui && npm run build --prefix ui
BOOTSTRAP_ADMIN_PASSWORD=development-admin-password DEMO_DATA=true go run ./cmd/server
```

Leaving `BCE_DATABASE_URL` empty runs BCE against an in-memory store for quick local evaluation.

### Connecting a client

Point either integration at your BCE deployment — the first retrieval automatically uploads and indexes the workspace. Full setup guide: **[bce-doc.wxnext.top](https://bce-doc.wxnext.top)**.

| Integration | How it works | Best for |
| :--- | :--- | :--- |
| **MCP** (`bce-tool`) | Configure `bce-tool` (or any `ace-tool-rs`-style client) in Cursor, Claude Code, etc. | Persistent IDE / coding-agent sessions |
| **Agent Skill** | Copy [`skills/bce/SKILL.md`](skills/bce/SKILL.md) to your agent's skills folder and set `BCE_BASE_URL` + `BCE_TOKEN` (see `/#skill` in the console) | On-demand one-shot `npx bce-tool --search` with no resident MCP process |
| **HTTP API** | Call `POST /agents/codebase-retrieval` directly with a cloud `project_id` | CI bots, custom agents, and shared team repos |

| Token type | Prefix | Scope & attribution |
| :--- | :--- | :--- |
| **Personal token** | `bce_...` | Full access (generated in Account settings); usage, quotas, and enhancement context follow the user |
| **Restricted access token** | `bcek_...` | Shown once; limited to `search` / `ingest` on cloud projects, or `config_read` / `config_write` for the configuration MCP endpoint (administrators only), with optional project allowlist, expiry, and revocation |

**Configuration over MCP.** An administrator's agent can connect to `<BCE_BASE_URL>/mcp` (streamable HTTP, `Authorization: Bearer <token>`) to view, test, tune, change, and reset the retrieval configuration. In **Account settings → Access tokens**, create a token with the purpose *Let an agent manage the configuration*. Ranking changes need a tuning run without regressions, service addresses and the embedding model wait for confirmation under **System settings**, and API keys are never exposed.

---

<p align="center" id="model-configuration">
  <img src=".github/assets/readme/en/section-04-models.svg" width="100%" alt="04 Models and cloud projects: cloud APIs, self-hosted weights, or CI snapshots." />
</p>

### Model presets

All model paths can be changed live from **Admin → System settings → Model services** or via environment variables. Without any model configured, BCE runs on lexical + structural retrieval.

#### 1. Out-of-the-box defaults (SiliconFlow)

One `MODEL_API_KEY` against `https://api.siliconflow.cn/v1` covers every path (or switch to local Ollama / vLLM):

| Path | Default model | Notes |
| :--- | :--- | :--- |
| Embedding | `Qwen/Qwen3-Embedding-8B` | 4096 dims |
| Reranker | `Qwen/Qwen3-Reranker-8B` | Jina/Cohere-compatible `/rerank` |
| Prompt enhancer | `Qwen/Qwen3.5-9B` | OpenAI chat protocol |
| Chunk summaries | `Qwen/Qwen3-8B` | Shares the enhancer endpoint and key |

#### 2. Recommended cloud setup (hosted instance)

| Path | Model | Provider |
| :--- | :--- | :--- |
| Embedding | `voyage-code-4` (1024 dims) | Voyage AI (`https://api.voyageai.com/v1`) |
| Reranker | `rerank-3` (Top-K 50) | Voyage AI (shared endpoint & key) |
| Prompt enhancer | `google/gemini-4-hydrogen` (`google-ai-studio,google-vertex`) | OpenRouter |
| Chunk summaries | `deepseek/deepseek-v4.1-flash-1017` (budget 10 / round) | OpenRouter |

Under **System settings → Model services → Embedding → API compatibility**, enable **Distinguish query & document (`input_type`)** (and set **Dimensions field** to `output_dimension` when specifying a custom dimension).

#### 3. Recommended self-hosted model — `ModaLeap/Canto-0.6B`

For private networks or zero cloud embedding/rerank fees, [**ModaLeap/Canto-0.6B**](https://huggingface.co/ModaLeap/Canto-0.6B) (Apache-2.0, ~1.3 GB BF16 / ~742 MB Apple Silicon MLX 8-bit) serves both 1024-d code embeddings and single-pass 8K listwise reranking from one 0.6B checkpoint:

| Path | Model | Notes |
| :--- | :--- | :--- |
| Embedding | `canto-0.6b` (1024 dims) | Enable **Distinguish query & document (`input_type`)** so BCE passes `query` / `document` |
| Reranker | `canto-0.6b` (Top-K 16–24) | Shares the same checkpoint; or enable **Separate reranker service** to pair local embeddings with cloud `rerank-3` (Top-K 50) |

> [!TIP]
> `Canto-0.6B` uses custom bidirectional attention (`modeling_canto.py`), so expose it via a lightweight PyTorch/MLX HTTP wrapper (`/v1/embeddings` + `/v1/rerank`) rather than stock Ollama/vLLM (~2.7 GB VRAM with Flash/cuDNN SDPA, or native Apple Silicon via MLX).

<details>
<summary><b>Choosing the enhancer model (field notes)</b></summary>

- **One model, several jobs** – drives `/prompt-enhancer` rewrites, spaceless-script (e.g. Chinese) term expansion, and broad-query decomposition. The summary model shares its endpoint and key.
- **Accuracy over speed** – an enhancement only pays off when it pinpoints the root cause (exact constant, call site, or state bug) rather than generic checklists (the hosted `gemini-4-hydrogen` takes ~7–11s of model time per call).
- **Summaries can be cheap and fast** – high-volume one-sentence descriptions need little reasoning; provider order is only a preference, so non-Google summary models route cleanly.
- **Mandatory-reasoning models work too** – OpenRouter calls disable reasoning by default; if a model refuses (e.g. Gemini), BCE retries once with minimal reasoning.

</details>

### Cloud projects (Experimental)

> [!NOTE]
> Disabled by default. Administrators can enable it under **Admin → System settings → General** (turning it off only blocks creating new ones; existing projects keep syncing and serving).

Host versioned snapshots on BCE so any agent can query repositories over HTTP via `project_id`, sharing the same content-addressed storage and hybrid retrieval pipeline:

- **Push sync (`Push`)** – run `bce-agent --once` in CI or locally to upload missing blobs and publish atomically (`POST /projects/{id}/publish`). Stores no Git credentials on the server — ideal for private/intranet repos.
- **Remote Git (`Git`)** – point BCE at a repository URL (public or read-only PAT); a single-concurrency worker probes HEAD via `ls-remote` and shallow-clones (`--depth=1`) through an SSRF-filtering loopback proxy. Supports manual sync, scheduled polling, and GitHub / Gitea / GitLab webhooks (`POST /webhooks/git/{id}`).

```bash
# Push & publish from CI / CLI
bce-agent --once \
  --server https://bce.example.com \
  --token "$BCE_TOKEN" \
  --project-id "$BCE_PROJECT_ID"

# Retrieve over HTTP
curl -s https://bce.example.com/agents/codebase-retrieval \
  -H "Authorization: Bearer $BCE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"project_id":"mp_...","information_request":"Where is authentication implemented?"}'

# Or query directly via CLI without cloning (bce-tool 0.0.11+)
npx -y bce-tool --base-url https://bce.example.com --token "$BCE_TOKEN" \
  --project-id "$BCE_PROJECT_ID" --search "Where is authentication implemented?"
```

> [!IMPORTANT]
> Remote Git allows `https://` only and blocks private/loopback and cloud metadata IPs by default; without `BCE_GIT_ALLOWED_HOSTS`, only admins can create remote Git projects. Intranet deployments can opt in via `BCE_GIT_ALLOW_HTTP` and `BCE_GIT_ALLOW_PRIVATE_HOSTS` (cloud metadata remains blocked).

---

<p align="center" id="configuration">
  <img src=".github/assets/readme/en/section-05-config.svg" width="100%" alt="05 Configuration and development: No separate vector DB, minimal knobs." />
</p>

### Essential environment variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `BCE_ADDR` | `:18181` | HTTP listen address |
| `BCE_DATABASE_URL` | empty | PostgreSQL connection URL, or `sqlite:///data/bce.db` (experimental); empty uses in-memory store |
| `BCE_ENCRYPTION_KEY` | empty | AES-256-GCM key for source encryption (required with PostgreSQL and SQLite) |
| `BCE_ENCRYPT_MODEL_KEYS` | `false` | Set to `true` to store the model API keys saved in the console encrypted with `BCE_ENCRYPTION_KEY`; existing keys are converted at startup. Old backups and unused database pages can still hold the plaintext, so replace the keys afterwards. Before downgrading to v0.5.2 or older, set it back to `false` and restart once. |
| `BOOTSTRAP_ADMIN_USERNAME` | `admin` | First administrator username |
| `BOOTSTRAP_ADMIN_PASSWORD` | generated | First administrator password (printed to logs if omitted) |
| `COOKIE_SECURE` | `false` | Set to `true` when deployed behind HTTPS |
| `MODEL_API_KEY` | empty | Bearer key shared across model paths (ignored by local servers) |
| `BCE_REDIS_ADDR` | empty | Optional Redis `host:port` for rate limits, retrieval cache, and sign-up codes |

<details>
<summary><b>All environment variables (models, Redis, sign-up / OAuth, remote Git)</b></summary>

<br />

**Session & demo**

| Variable | Default | Description |
| :--- | :--- | :--- |
| `SESSION_TTL` | `24h` | Local session lifetime |
| `DEMO_DATA` | `true` | Seed a demo repository and developer account |
| `BCE_REDIS_PASSWORD` | empty | Redis password |
| `BCE_REDIS_DB` | `0` | Redis logical database for all BCE keys. Use a separate database when sharing an instance. Redis result caching requires `BCE_ENCRYPTION_KEY` and stores encrypted snippets for up to six hours. |

**In-process caches**

| Variable | Default | Description |
| :--- | :--- | :--- |
| `BCE_TF_CACHE_MB` | `0` | BM25 term-frequency cache budget in MB; `0` uses the default: 192 with PostgreSQL, 48 with SQLite |
| `BCE_BLOB_CACHE_MB` | `0` | File content and chunk cache budget in MB (paths and snapshot manifests take another 1/4 and 1/8 of it); `0` uses the default: 256 with PostgreSQL, 64 with SQLite |

**Model endpoints & tuning**

| Variable | Default | Description |
| :--- | :--- | :--- |
| `EMBEDDING_PROVIDER` | `openai-compatible` | `ollama` / `openai-compatible` |
| `EMBEDDING_URL` | `https://api.siliconflow.cn/v1` | Embedding service endpoint |
| `EMBEDDING_MODEL` | `Qwen/Qwen3-Embedding-8B` | Code/query embedding model |
| `EMBEDDING_DIMENSIONS` | empty | Optional vector width requested from the model |
| `RERANKER_MODEL` | `Qwen/Qwen3-Reranker-8B` | Cross-encoder rerank model (reuses embedding endpoint & key) |
| `RERANKER_TOP_K` | `24` | Number of fused candidates sent to the reranker |
| `ENHANCER_URL` | `https://api.siliconflow.cn/v1` | Prompt-enhancer LLM endpoint |
| `ENHANCER_MODEL` | `Qwen/Qwen3.5-9B` | Prompt-enhancer, term-expansion, and broad-query decomposition model |
| `BCE_EXPANSION_CONCURRENCY` | `0` | Positive values enable a per-process limit for shared term expansion (try 2). At capacity, new queries skip expansion. Zero keeps request cancellation and disables reuse. |
| `SUMMARY_MODEL` | `Qwen/Qwen3-8B` | Chunk-summary model (shares enhancer endpoint/key); `none` disables summaries |

When enabled, a term expansion may finish after the search returns, up to 5 seconds total. Identical requests share a call. Each process keeps up to 2048 completed expansions for 6 hours. Redis can still serve the first result until it expires. Reuse can affect ranking on a later cache miss, so evaluate it on representative queries before rollout.

**Sign-up, email & OAuth**

| Variable | Default | Description |
| :--- | :--- | :--- |
| `BCE_PUBLIC_URL` | empty | Public base URL (e.g. `https://bce.example.com`), used for OAuth callbacks. Passkeys need it to be an HTTPS domain and stop working when the domain changes |
| `SMTP_HOST` / `SMTP_PORT` | `smtp.gmail.com` / `587` | Mail server for sign-up verification codes |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | empty | Mail account; email sign-up stays hidden until set |
| `SMTP_FROM` | `SMTP_USERNAME` | Sender address |
| `TURNSTILE_SITE_KEY` / `TURNSTILE_SECRET_KEY` | empty | Cloudflare Turnstile check on sign-up |

To sign in with LinuxDo or your own OAuth2 / OpenID Connect service, set `BCE_PUBLIC_URL`, register `{BCE_PUBLIC_URL}/api/v1/auth/oauth/callback` with the service, and fill in **System settings › Login** in the console. For LinuxDo, use `https://connect.linux.do/oauth2/authorize`, `https://connect.linux.do/oauth2/token` and `https://connect.linux.do/api/user`, leave the scope blank, and set the user ID field to `id` and the username field to `username`.

To hear when a model service refuses requests because its account is out of balance, add a channel in **System settings › Notifications**: Bark, PushPlus, ServerChan, Telegram, WeCom, DingTalk, Feishu or a webhook. Nothing is sent until you add one.

**Remote Git (Cloud projects)**

| Variable | Default | Description |
| :--- | :--- | :--- |
| `BCE_GIT_ALLOWED_HOSTS` | empty | Comma-separated host allowlist for non-admin remote Git projects (supports `*.example.com`) |
| `BCE_GIT_ALLOW_PRIVATE_HOSTS` | `false` | Allow private/loopback IP and intranet Git remotes (cloud metadata stays blocked) |
| `BCE_GIT_ALLOW_HTTP` | `false` | Allow `http://` Git remotes for internal self-hosted deployments |
| `BCE_GIT_MAX_REPO_MB` | `200` | Temporary disk ceiling (MB) for a single shallow Git clone |
| `BCE_GIT_SYNC_TIMEOUT` | `3m` | Timeout for a single remote Git sync |

</details>

### Chat parameter overrides

Under **System settings → Model services → Language models → Advanced parameter overrides**, enter a JSON object of up to 4096 bytes per role. Prompt overrides apply only to `/prompt-enhancer`. Query expansion and decomposition keep their own settings. Summaries use separate overrides even when both models share a name. Use **Test connection** before saving.

To disable thinking, use `{"reasoning_effort":"none"}` or `{"enable_thinking":false}` as required by the provider. Explicit thinking parameters take priority over the OpenRouter controls above the editors.

Overriding token limits can truncate output. Prompt enhancement normally allows 700 tokens and summaries use 80 tokens per chunk in the batch. Adding `max_completion_tokens` keeps `max_tokens` unless you set it to `null`. Top-level fields replace defaults, including whole nested objects. Use `null` to remove a field or leave the editor blank to reset. BCE manages `model`, `messages` and `stream`. Keep secrets out of these fields.

### Development

```bash
go test ./...
npm run build --prefix ui
```

The production image builds the React frontend first, embeds it into `bce-server` (compiled with CGO for tree-sitter), and ships `bce-agent` alongside it.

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
