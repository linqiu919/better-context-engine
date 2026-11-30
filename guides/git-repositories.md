# Server-managed Git repositories

[中文](git-repositories.zh-CN.md) · [README](../README.md)

BCE maintains remote branches on the server and publishes searchable snapshots. Agents use a stable `repository_id` to retrieve the latest published version without maintaining local source or indexes.

## Configure and import

1. Set `BCE_GIT_ENABLED=true` and install Git and `openssh-client` on the server. The Docker image includes both. Use PostgreSQL for persistent storage; in-memory storage does not survive restarts.
2. Open **Git management** and add an HTTP, HTTPS or SSH repository address. No domain or IP allowlist is required. Configure credentials as described below, then use **Test connection** to check access and see the branch count and default branch. Save, then click **Import branch** and search within the branch dropdown to select a branch.
3. Choose manual sync or an interval of 5, 15 or 60 minutes. The imported branch appears in **My projects**, where you manage synchronization and view graphs. Already imported branches are marked in the dropdown and do not create duplicate projects. Open **Details** to manage sync or copy a request example containing the repository ID from its **HTTP access** tab. Use **Search inspect** in the sidebar to test retrieval.

Credentials are encrypted with `BCE_ENCRYPTION_KEY` in PostgreSQL and are never returned by the API. The source URL is fixed after creation; create another configuration to use a different remote. Credentials can be rotated without changing the source identity.

### Addresses and credentials

Copy the clone address from your Git provider. Supported forms include the following placeholders; a trailing `.git` is optional in every form.

| Transport | Example | Credentials |
| :--- | :--- | :--- |
| HTTP | `http://git.example.com/team/project` | Optional username and PAT or server-supported password |
| HTTPS | `https://git.example.com/team/project.git` | Optional username and PAT or server-supported password |
| SSH, scp-style | `git@git.example.com:team/project.git` | Private key without a passphrase |
| SSH URL | `ssh://git@git.example.com:2222/team/project` | Private key without a passphrase |

For HTTP(S), public repositories need no credentials. Enter a read-only PAT in **Access token (PAT) or password**; the authentication username is optional and defaults to `oauth2` when only a token is supplied. Set an explicit username if your provider requires one, including for password or deploy-token authentication. Grant the token read access to the selected repository; for GitLab, use `read_repository`. Enterprise SSO may require organization authorization or administrator approval for the token. A browser sign-in session does not supply Git credentials. Passwords work only where the Git server permits them.

Git handles HTTP(S) redirects for the initial request (`http.followRedirects=initial`); credentials must not be forwarded across origins (scheme, host or port). Do not put passwords or tokens in repository URLs. Local paths, `file`/`ext` transports and command/option injection are rejected.

For SSH, paste the complete private key without a passphrase into the private-key field. The API reuses the encrypted, write-only `credential_token` field for this key. The SSH login comes from the repository address and defaults to `git` when omitted; `credential_username` does not override it. BCE writes the key only to a task-owned file with mode `0600`, then removes it after the operation. It does not inherit the host's SSH agent or SSH configuration, or enable agent forwarding.

SSH host keys are persisted in application-owned `known_hosts` under the Git temporary root (`BCE_GIT_TEMP_DIR`). `StrictHostKeyChecking=accept-new` accepts a first-seen key and rejects a changed key. Preserve this file across jobs and, to preserve trust across restarts or container replacement, persist that directory. If a host key changes, verify the replacement through a trusted channel before updating its entry. Task cleanup removes temporary objects and private keys while retaining `known_hosts`.

### Test and update credentials

Connection tests only read remote refs and do not save configuration, import code or enqueue sync. In repository settings, a blank credential field uses the saved token or private key; **Clear saved credentials** tests without that credential. Changing the URL or credentials clears the previous test result. Connection tests can be cancelled. **Refresh list** reloads saved configurations; use a project's **Sync now** to fetch and index code.

The console uses `POST /api/v1/git-sources/test` with `remote_url` and optional `credential_username` and `credential_token`. It returns `branch_count` and `default_branch`. To test edits, use `POST /api/v1/git-sources/{id}/test`: the URL is immutable, omitted credentials retain saved values and a null token clears it for that test only. When saving with PATCH, omitting `credential_token` keeps the credential, null or an empty string clears it, and a nonempty value replaces it. These semantics apply to both HTTP tokens and SSH private keys. Both test endpoints reuse console session authentication and CSRF protection, a one-minute timeout and the branch-query limit of 10 requests per user per minute. A successful test with zero branches means the repository is accessible but has no branches to import; exceeding branch or response limits returns an error rather than a partial count.

Each imported branch is an independent Git project. MCP projects with the same name and branch remain separate and cannot overwrite its snapshots.

## Retrieve through HTTP

Set `BCE_BASE_URL` to your deployment URL and `BCE_TOKEN` to the repository owner's personal ACE token, generated in account settings. Replace `repo_example` with the imported branch's repository ID.

```bash
curl "$BCE_BASE_URL/agents/codebase-retrieval" \
  -H "Authorization: Bearer $BCE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"repository_id":"repo_example","information_request":"Where is authentication handled?","max_output_length":0}'
```

The response includes `repository_id`, `snapshot_id`, the full commit and `formatted_retrieval`. Retrieval uses the published snapshot and does not create or modify an MCP checkpoint.

| Condition | Behavior |
| :--- | :--- |
| No snapshot published yet | `409`; wait for the first successful sync |
| Repository missing or owned by another user | `404` |
| Shared deployment token | Cannot query managed repositories; use the owner's personal token |
| `repository_id` combined with client blob/checkpoint or project metadata | Invalid request; use a single retrieval mode |

Console inspect continues to send `snapshot_id`, `query` and `max_output_length`. Existing project-list API behavior is preserved; add `?include_git=true` to include Git projects.

Both Git and MCP projects expose **HTTP access** in My projects with a copyable request. MCP uses the same endpoint with `blobs.checkpoint_id` to query an existing snapshot without uploading source again. Preserve the example's `project_name` and `git` metadata. This mode follows the existing workspace protocol, updating project activity and the personal checkpoint. After another MCP upload, obtain the latest checkpoint; a Git `repository_id` always resolves to the latest published snapshot.

```json
{"blobs":{"checkpoint_id":"ckpt_example"},"project_name":"my-project","git":{"branch":"main","worktree":false},"information_request":"Where is authentication handled?","max_output_length":0}
```

## Browse sync history

The **Sync history** tab displays newest records first, 20 per page, with previous, next and back-to-latest controls. Records load only when the tab opens. During a sync, only the latest page refreshes automatically; browsing older records remains stable. Error details expand on demand.

`GET /api/v1/repositories/{id}/sync-jobs` reuses console session authentication and repository permissions. Optional `limit` accepts 1–100 and defaults to 20. Responses retain `jobs` and add `next_cursor`. When nonempty, pass it unchanged as `cursor` for the next request with the same repository and page size. An empty value means there are no more records. Cursors order by creation time and job ID so newly inserted jobs do not shift subsequent pages.

Pagination bounds each read; job history is not automatically deleted. The 24-hour retention below applies to old snapshots, not sync records.

## Synchronization and quotas

A sync fetches a fixed commit, prepares the lexical index and atomically publishes a snapshot. Embeddings are added asynchronously. Failed syncs keep the last published version searchable. With PostgreSQL, queued jobs survive restarts; interrupted running jobs fail safely and can be retried. The scheduler supports one BCE server instance per database.

MCP and Git share the account's storage allowance. Accepted MCP uploads reserve capacity until retrieval archives them and settles deduplicated ownership. Admission checks or garbage collection clear unarchived reservations after 24 hours. MCP retries and empty batches still count toward the daily upload request allowance; a Git sync with no new owned content does not. Startup settles interrupted jobs and releases unused reservations even when Git syncing is disabled.

Prior published snapshots are retained for 24 hours. Physical deletion has a 10-minute grace period for active reads.

## Resource and transport limits

HTTP, HTTPS and SSH (scp-style and `ssh://`) are supported. Hooks, recursive submodules, LFS downloads, inherited system/user credential helpers and arbitrary remote helpers are disabled. Git and SSH run with isolated configuration and environment. HTTPS keeps TLS verification enabled; configure the system trust store for a private CA.

| Resource | Limit per sync |
| :--- | :--- |
| Tree entries | 50,000 |
| Indexed text files | 20,000 |
| File size | 1 MiB |
| Total text | 200 MiB |
| Temporary space | 1 GiB budget, checked every 50 ms |

Exceeding a total resource limit fails the sync. Temporary Git objects contain plaintext source until cleanup; restrict access to the server's temporary directory. Set `BCE_GIT_TEMP_DIR` to use a dedicated location. Concurrency and timeout settings are listed in the [README configuration table](../README.md#configuration).

## Upgrade and disable

Database migration is additive and runs at startup. Back up the database before upgrading.

Set `BCE_GIT_ENABLED=false` to disable Git management and synchronization. MCP and published-snapshot retrieval continue to work.

To roll back to an older server version, stop this version and restore the pre-upgrade database backup: older servers do not understand Git ownership and retention rules. Restoring that backup discards later writes. Do not run old and new versions concurrently against the same database.
