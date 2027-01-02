<p align="right">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img src=".github/assets/readme/en/hero.svg" width="100%" alt="Better Context Everywhere — keeps the rules, memories and code context of a team in one place for every coding tool. Self-hostable." />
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

Better Context Everywhere (BCE) keeps the development rules, project memories and code context of a team in one place, for Claude Code, Codex, Cursor and every other coding tool it uses. Rules and memories are maintained once and outlast a change of tools, sessions or people.

| Capability | What it does |
| :--- | :--- |
| **One set of rules** | Rules for the company, a team, a project or yourself. An agent receives only those that fit its task. What agents propose for a team stays a draft until somebody with the permission publishes it |
| **Memories you can rely on** | Only decisions, conventions and pitfalls the code does not show, each marked with who confirmed it. Processes and commands need a person's confirmation; once its code has changed, a memory no person has confirmed no longer comes along |
| **Shared by every tool** | Works with any coding tool that supports MCP, with nothing to repeat per tool or repository |
| **Teams and audit** | Roles, company sign-in, offboarding and an activity log |

> [!WARNING]
> Rules help agents work the way you want, but cannot guarantee it. Keep enforcing security and compliance requirements with code checks, CI and permissions.

The server is a single binary written in Go, requiring only **PostgreSQL (with pgvector)** and one model endpoint (or, for personal use, a single SQLite file — experimental), with no separate vector database or message queue.

> [!NOTE]
> Uploaded source is encrypted at rest with **AES-256-GCM**. Blobs are content-addressed (`sha256(path+content)`) and deduplicated across users, branches, and worktrees so sibling branches only cost their diff.

---

<p align="center" id="screenshots">
  <img src=".github/assets/readme/en/section-01-proof.svg" width="100%" alt="01 The console: rules, memories and search in one place." />
</p>

BCE ships an embedded console (`go:embed`, English & Chinese, light & dark themes) where you manage rules, memories, teams and projects, and can inspect why each snippet was found, monitor index health, and tune models live without redeploying.

| Development rules | Project memories |
| :---: | :---: |
| ![Development rules](.github/assets/bce-rules.png) | ![Project memories](.github/assets/bce-memory.png) |

<p align="center">
  <img src=".github/assets/bce-search.png" alt="Search test: the code returned to the agent, and how long it took" width="100%" />
</p>

<details>
<summary><b>Show the other console screenshots (10)</b></summary>

<br />

**Workspace**

| Team overview | Project and search activity |
| :---: | :---: |
| ![Team overview](.github/assets/bce-overview.png) | ![Project and search activity](.github/assets/bce-projects.png) |

| Member management | Usage details |
| :---: | :---: |
| ![Member management](.github/assets/bce-members.png) | ![Usage details](.github/assets/bce-mcp-usage.png) |

**Platform administration**

| Model services | User management |
| :---: | :---: |
| ![Model services](.github/assets/bce-admin-settings.png) | ![User management](.github/assets/bce-admin-users.png) |

| Monitoring | Audit log |
| :---: | :---: |
| ![Monitoring](.github/assets/bce-admin-analytics.png) | ![Audit log](.github/assets/bce-admin-audit.png) |

**Connecting agents**

| MCP client | Agent Skill |
| :---: | :---: |
| ![MCP client](.github/assets/bce-mcp.png) | ![Agent Skill](.github/assets/bce-skill.png) |

</details>

---

<p align="center" id="rules-and-memories">
  <img src=".github/assets/readme/en/section-02-governance.svg" width="100%" alt="02 Rules, memories and teams: maintained once, shared by every agent." />
</p>

### Development rules

Save the conventions of your company, a team, a project or yourself as rules. Agents receive those that fit the task whenever they search the code and before they change a file.

- **Scope** – company, team, project or personal, each marked Must or Should. In a conflict Must wins; between two Should rules, the more specific scope wins.
- **When they apply** – always, by topic, by file (such as `migrations/**`) or on request. Once the rules for a task exceed the size limit, the rest are given as titles only, so they do not crowd the context.
- **Import what you have** – paste text, upload Markdown, plain text or Word files, or pick an `AGENTS.md` or `CLAUDE.md` already in the project. You review the resulting rules one by one before they take effect.
- **Maintain them in conversation** – tell an agent "write commit messages in English from now on" and it saves a rule. Personal rules and those of your own projects apply at once; team and company rules stay drafts until somebody with the permission publishes them.

### Project memories

Memories hold what the code itself cannot show, and reach agents when a task calls for them. The aim is a few accurate ones, not many.

| Type | Example |
| :--- | :--- |
| Decision | Payment retries have a queue of their own, because reconciliation jobs slowed them down in the shared one |
| Convention | Never write full card numbers to the log |
| Pitfall | The reconciliation file is created at 2 a.m.; reading it earlier returns an empty file |
| Process | Stop the reconciliation timer before a release |

- **Tied to code** – every memory states its reason and can point at up to five places in the code. When that code changes, the memory is marked for review, and no longer comes along unless a person has confirmed it.
- **Confirmed by people** – processes, and memories with commands or URLs, are used only after you confirm them; team memories are shared and confirmed by people. A check by an agent does not count as a person's confirmation.
- **Kept short** – personal memories saved by agents are archived after 90 days without another check or confirmation. AI organizing finds duplicates, contradictions and outdated entries, but only suggests; you decide.
- **Import and export** – bring in the memories Claude Code keeps on your machine, or export confirmed ones as `AGENTS.md` for tools not connected to BCE.

### Teams and companies

- **Team space** – members share rules, memories, repositories and cloud projects, as owners, admins or members. Once a repository is added to the team, its rules and memories apply to every member who opens it locally, with nothing to set up per person.
- **Company sign-in** – connect your OAuth2 / OpenID Connect system, add new accounts to a team automatically, and turn off the other ways to sign in for everyone but administrators.
- **Offboarding** – disabling an account revokes its personal tokens at once. Their teams can be given a new owner and their personal cloud projects moved to a team; memories shared with a team stay with it.
- **Audit** – sign-ins, member changes, edits to rules and settings, and every model request the server sends, with filters and export.

See [Development rules](https://bce-doc.wxnext.top/#/rules), [Project memories](https://bce-doc.wxnext.top/#/memories) and [Teams](https://bce-doc.wxnext.top/#/teams) for details.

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
| **Ecosystem plugins** | Using BCE from the input box of DeepSeek Harness (`dsh-bce`), EnsoCode, Paseo, etc. | [Plugins](https://bce-doc.wxnext.top/#/plugins) |
| **Cloud projects (HTTP)** | Querying CI-pushed or Git-synced repos via `project_id` with scoped `bcek_` tokens | [Cloud projects](https://bce-doc.wxnext.top/#/cloud-projects) |
| **Config MCP (`/mcp`)** | Letting an admin agent inspect, A/B-tune, and update retrieval settings over Streamable HTTP | [Config MCP](https://bce-doc.wxnext.top/#/config-mcp) |

### Setting up rules and memories

Code search works as soon as a client is connected. For rules and memories, start from what you already have:

1. **Import rules** – choose **Import rules** on the **Rules** page of the console and pick your existing guidelines.
2. **Import memories** – if you use Claude Code, run this in the project directory, choose what to keep, then confirm it in the console:

   ```bash
   npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" --import-memory
   ```

3. **Turn on teams** – to work with others, turn teams on under **Settings → General → How BCE is used**, then invite members and add the team's repositories.

> [!NOTE]
> Rules, memories and teams need engine `v0.6.0` and `bce-tool v0.1.0`.

---

<p align="center" id="how-it-works">
  <img src=".github/assets/readme/en/section-04-retrieval.svg" width="100%" alt="04 Code search: three-way recall inside a five-second budget." />
</p>

<p align="center">
  <img src=".github/assets/readme/en/architecture.svg" width="100%" alt="BCE two-lane architecture: real-time delta upload with AES-256-GCM encryption and tree-sitter AST chunking, plus a 5-second budgeted three-way retrieval pipeline (BM25, AST/path structure, pgvector 1-bit coarse search) fused by RRF and cross-encoder reranking." />
</p>

Search results come with the rules and memories that bear on the question. The code itself is handled as follows:

1. **Delta ingest** – clients probe `/blobs/missing` or sync via `/checkpoint-blobs`, uploading only unseen files; AST chunks are written immediately so the workspace is searchable right away while vectors backfill in the background.
2. **Three-way parallel recall** – BM25 lexical search (bounded in-memory TF cache, `camelCase`/`snake_case` splitting) + path/AST symbol structural scoring + `pgvector` semantic scoring (1-bit binary-quantized coarse screening enabled by default), fused via RRF with live-tunable channel weights (see [Retrieval tuning](https://bce-doc.wxnext.top/#/selfhost-tuning)).
3. **Rerank, curate & broad fallback** – cross-encoder reranking followed by per-file caps, adjacent-fragment merging, and small-fragment expansion; weak first-pass matches automatically switch to broad mode (LLM sub-query decomposition, manifest priors, skeleton excerpts).

> [!IMPORTANT]
> Every retrieval runs under a unified **5-second budget**. Optional model stages (query expansion, reranking, inline embedding) degrade independently with cooldowns rather than failing the request, so lexical and structural search stay available even without a model key.

### Search and indexing

- **Retrieval & caching** – RRF hybrid recall, cross-encoder reranking, stateless `path_prefix`/`exclude_paths` filters, `<more_candidates>` truncated-hit clues, single-flight coalescing, and optional encrypted Redis result caching.
- **Indexing & lifecycle** – tree-sitter AST chunking (8 language grammars, method-level, regex/window fallback), model-isolated vector storage with automatic backfill on model switch, and configurable idle project cleanup.

---

<p align="center" id="model-configuration">
  <img src=".github/assets/readme/en/section-05-models.svg" width="100%" alt="05 Models and cloud projects: cloud APIs, self-hosted weights, or CI snapshots." />
</p>

### Model presets

All model paths can be changed live from **Console → Settings → Model services** (including per-role JSON parameter overrides, multi-key rotation, and encrypted key storage). Without any model configured, BCE still runs lexical + structural retrieval.

| Preset | Embedding & Reranker | Enhancer & Summaries | Guide |
| :--- | :--- | :--- | :--- |
| **Out-of-the-box (SiliconFlow)** | `Qwen3-Embedding-8B` + `Qwen3-Reranker-8B` | `Qwen3.5-9B` + `Qwen3-8B` (single `MODEL_API_KEY`) | [Model configuration](https://bce-doc.wxnext.top/#/selfhost-models) |
| **Recommended cloud** | Voyage AI `voyage-code-4` + `rerank-3` | OpenRouter `gemini-4-hydrogen` + `deepseek-v4.1-flash-1017` | [Model configuration](https://bce-doc.wxnext.top/#/selfhost-models) |
| **Self-hosted local** | [**ModaLeap/Canto-0.6B**](https://huggingface.co/ModaLeap/Canto-0.6B) (Apache-2.0, 0.6B dual-use) | Optional local or cloud LLM | [Local model Canto](https://bce-doc.wxnext.top/#/selfhost-canto) |

AI organizing, and splitting long documents when rules are imported, use a separate **organizing model**. It defaults to the service of the language model and can point at a model inside your network. Without one, imported rules are split by heading and AI organizing is unavailable.

### Cloud projects (Experimental)

Disabled by default (enable under **Console → Settings → General**). Host versioned snapshots on BCE so any agent can query repositories over HTTP (`POST /agents/codebase-retrieval`) or CLI without cloning locally:

- **Push sync (`Push`)** – run `bce-agent` in CI or locally to upload deltas and publish atomically with no Git credentials stored on the server.
- **Remote Git (`Git`)** – point BCE at a repository URL for manual, scheduled, or webhook-triggered shallow clones through an SSRF-filtering loopback proxy.

See the [Cloud projects guide](https://bce-doc.wxnext.top/#/cloud-projects) for CI workflows, CLI/HTTP examples, and token scoping.

---

<p align="center" id="configuration">
  <img src=".github/assets/readme/en/section-06-config.svg" width="100%" alt="06 Configuration and development: no separate vector DB, minimal knobs." />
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

### Security and stack

- **Access & security** – ace-tool-rs-compatible endpoints (`/blobs/missing`, `/batch-upload`, `/checkpoint-blobs`, `/agents/codebase-retrieval`, `/prompt-enhancer`), personal (`bce_`) and scoped (`bcek_`) tokens stored as SHA-256, per-user quotas, email-code sign-up (Turnstile), OAuth / LinuxDo, Argon2id, passkeys, CSRF, RBAC, and audit log.
- **Stack & ecosystem** – Go 1.26 (CGO, tree-sitter) + embedded React 17 console · PostgreSQL 16 + pgvector or SQLite (experimental), optional Redis · multi-arch Docker image (`amd64` / `arm64`, port `18181`) · [bce-tool](https://github.com/linqiu919/bce-tool-rs) (MCP / CLI) and [ecosystem plugins](https://bce-doc.wxnext.top/#/plugins).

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
