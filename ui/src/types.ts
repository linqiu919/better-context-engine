export type Role = 'user' | 'admin'
export type User = { id:string; username:string; role:Role; disabled:boolean; email?:string; avatar_url?:string; linuxdo_id?:number; linuxdo_username?:string; trust_level?:number; max_output_tokens?:number; auto_purge_days?:number; memory_off?:boolean; quota_storage_mb?:number; quota_daily_retrieval?:number; quota_daily_enhance?:number; quota_daily_upload?:number; rpm_retrieval?:number; rpm_upload?:number; rpm_enhance?:number; created_at:string; last_active_at:string; repositories?:number; storage_bytes?:number; search_p95_ms?:number; retrieval_today?:number; enhance_today?:number; upload_today?:number }
// SiteView is what an administrator sets for every page's frame; an empty
// address hides its link.
export type SiteView = { company_name:string; company_icon:string; docs_url:string; ecosystem_url:string; github_url:string; nav_mcp:boolean; nav_skill:boolean }
// oauth_name is set while the OAuth2 login is on.
export type AuthConfig = SiteView & { registration_enabled:boolean; turnstile_site_key:string; oauth_name?:string; oauth_linuxdo?:boolean; oauth_only?:boolean; passkey_origin?:string; email_domains?:string[]; version?:string }
export type QuotaSettings = { storage_limit_mb:number; daily_retrieval:number; daily_enhance:number; daily_upload:number; rpm_retrieval:number; rpm_upload:number; rpm_enhance:number }
// QuotaPageSettings adds the idle-project window new accounts start with and
// what a team may store.
export type QuotaPageSettings = QuotaSettings & { default_auto_purge_days:number; team_storage_mb:number }
export type QuotaStatus = { limits:QuotaSettings; unlimited:boolean; usage:{ storage_bytes:number; retrieval:number; enhance:number; upload:number } }
export type Overview = { repositories:number; files:number; chunks:number; embedded_chunks:number; storage_bytes:number; healthy:number; lagging:number; failed_jobs:number; active_users:number; site?:LatencyProfile; recent_updates?:IndexJob[]; project_searches?:{ name:string; count:number }[] } & LatencyProfile
export type LatencyProfile = { search_p50_ms:number; search_p95_ms:number; search_p99_ms:number; latency_points:MetricPoint[]|null; latency_hours:{ hour:string; p50_ms:number; p95_ms:number }[]|null }
// IndexJob is one recorded index update; repository reads "name (branch)".
export type IndexJob = { id:string; repository:string; status:'queued'|'running'|'completed'|'failed'|'cancelled'; files_added:number; files_updated:number; files_deleted:number; error?:string; created_at:string; completed_at?:string }
export type MetricPoint = { scope:string; repository_id?:string; name:string; value:number; timestamp:string }
export type SearchHit = { path:string; start_line:number; end_line:number; symbol?:string; content:string; score:number; lexical_score:number; path_score:number; symbol_score:number; semantic_score:number; rerank_score?:number }
export type SearchResponse = { formatted_retrieval:string; hits:SearchHit[]; duration_ms:number; candidate_count:number; token_estimate:number; degraded:boolean }
export type BceUsage = { user_id:string; username:string; avatar_url?:string; endpoint:string; calls:number; units:number; last_day:string }
export type BceUsageDay = { day:string; endpoint:string; calls:number; units:number }
export type BceProject = { name:string; branch?:string; worktree?:boolean; protected?:boolean; branch_protected?:boolean; owner_id?:string; owner_username?:string; snapshot_id:string; file_count:number; chunk_count:number; embedded_count:number; storage_bytes:number; updated_at:string }
export type ManagedProjectGit = { remote_url:string; auth_type:'none'|'pat'|string; has_credential:boolean; has_webhook:boolean; sync_interval_min:number; status:'idle'|'queued'|'syncing'|'error'|string; last_error?:string; last_sync_at?:string; next_sync_at?:string; sync_requested_at?:string }
// AdminProjectDetail is what an administrator sees of a project besides its row.
// searches are those of the last 60 days; a team's project has no model_calls.
export type AdminProjectDetail = { searches:{day:string;count:number}[]; model_calls?:ModelCallTotals; languages:{name:string;file_count:number;size_bytes:number}[]; redundant_files:number; redundant_bytes:number; patterns:string[]; updates:{at:string;added:number;removed:number;failed?:boolean;error?:string}[] }
export type GitPolicy = { can_create_git:boolean; allow_http:boolean; allow_private_hosts:boolean; allowed_hosts:string[] }
export type GitProbeResult = { ok:boolean; default_branch:string; branches:string[]; truncated?:boolean }
export type ManagedGitSyncRun = { id:string; project_id:string; trigger:string; status:'success'|'noop'|'error'|string; branch:string; commit?:string; files:number; uploaded:number; duration_ms:number; error?:string; started_at:string; finished_at:string }
// ManagedProject: a cloud project (kind 'managed'), either push-synced (git absent) or remote Git synced (git present).
export type ManagedProject = BceProject & { id:string; kind:'managed'; commit:string; published_at?:string; created_at:string; git?:ManagedProjectGit; webhook_secret?:string; team_id?:string }
// ProjectRow is one row of the merged project list: an MCP project, or a managed one.
export type ProjectRow = BceProject & { id?:string; kind?:'managed'; commit?:string; published_at?:string; created_at?:string; team_id?:string; git?:ManagedProjectGit }
export type ApiScope = 'search' | 'ingest' | 'config_read' | 'config_write'
export type Passkey = { id:string; name:string; created_at:string; last_used_at?:string }
export type ApiToken = { id:string; name:string; token_prefix:string; scopes:ApiScope[]; project_ids:string[]; expires_at?:string; last_used_at?:string; created_at:string; creator?:string }
export type TeamRole = 'owner' | 'admin' | 'member'
// Team: role is the caller's, empty when they are not in it.
export type Team = { id:string; name:string; storage_limit_mb:number; share_review:boolean; created_at:string; role:TeamRole|''; owner_id:string; owner_name:string; members:number; projects:number }
// TeamDetail adds the storage in use and the limit in MB that applies. The list
// of all teams also counts the searches and enhancements of the last 30 days.
export type TeamDetail = Team & { storage_bytes:number; storage_limit:number; searches:number; enhances:number }
export type TeamMember = { user_id:string; username:string; email:string; avatar_url?:string; disabled:boolean; role:TeamRole; joined_at:string; last_active_at:string }
export type TeamInvite = { id:string; email:string; role:TeamRole; created_at:string; expires_at:string }
export type InvitePreview = { team_id:string; team:string; role:TeamRole; inviter:string; members:number; joined:boolean }
export type TeamRepo = { id:string; name:string; created_at:string; keys:{key:string;label:string}[] }
// TeamUsageRow: user_id is empty for the team's own tokens, and for everyone
// when the caller may not see who called.
export type TeamUsageRow = { day:string; user_id:string; username:string; endpoint:string; count:number }
export type RuleTrigger = 'always' | 'topic' | 'files' | 'manual'
export type RuleStatus = 'draft' | 'active' | 'disabled'
export type RuleScope = 'org' | 'team' | 'project' | 'user'
export type RuleSettings = { title:string; body:string; trigger:RuleTrigger; must:boolean; paths?:string[]; topics?:string[]; reason?:string; origin?:string }
// project_key and project (its name) are set for the rules of one project; uses
// counts the last 30 days.
export type DevRule = RuleSettings & { id:string; scope:RuleScope; team_id?:string; project_key?:string; project?:string; status:RuleStatus; version:number; created_at:string; updated_at:string; uses:number; can_edit:boolean; tokens:number }
// RuleProject is a repository or cloud project rules can be for. keys are what
// it is known by in rules; workspaces (names) and cloud (IDs) are the user's
// projects behind it. files: instruction files can be read from it.
export type RuleProject = { id:string; label:string; team_id?:string; keys:string[]; workspaces:string[]; cloud:string[]; can_edit:boolean; files:boolean }
export type RuleList = { rules:DevRule[]; projects:RuleProject[]; teams:{id:string;name:string;can_edit:boolean}[]; org:boolean; can_edit_org:boolean; always_limit:number }
export type RuleVersion = RuleSettings & { version:number; changed_by:string; created_at:string }
export type RuleDetail = { rule:DevRule; versions:RuleVersion[]; uses:Record<string,number> }
// RuleMatch: detail is the file or description that matched; without full only
// the title is given.
export type RuleMatch = { id:string; reason:RuleTrigger; detail?:string; full:boolean }
// RuleDraft is a rule found in a document, taken from the lines from-to. other
// is the existing rule problem is about.
export type RuleDraft = RuleSettings & { from:number; to:number; problem?:'vague'|'duplicate'|'conflict'; note?:string; other?:string }
export type RuleDocument = { name:string; text:string; hash:string; drafts:RuleDraft[]; by_model:boolean; partly?:boolean }
// PersonalToken is empty when it exists but can no longer be decrypted.
export type PersonalToken = { token:string; exists:boolean }
// RuleSource is an imported file whose content is different now; ref is the
// RuleProject it is in.
export type RuleSource = { id:string; scope:RuleScope; team_id?:string; ref:string; path:string; project:string }
export type MemoryKind = 'decision' | 'convention' | 'pitfall' | 'process'
export type CodePlace = { path:string; start:number; end:number }
export type MemoryContent = { kind:MemoryKind; title:string; body:string; reason:string; anchors?:CodePlace[] }
// CodeCheck is how a place a memory is about looks now: where it is, its lines
// that are new, and the code from line code_start on, some of it around it.
export type CodeCheck = CodePlace & { state:'same'|'changed'|'gone'; changed?:number[]; code?:string[]; code_start?:number }
// ProjectMemory: project_id is the RuleProject it is about, uses counts the
// last 30 days, wrong the people who found it outdated. check is missing when
// there is no index to compare with.
export type ProjectMemory = MemoryContent & { id:string; team_id?:string; project_key:string; project:string; project_id:string; branch?:string; status:'pending'|'active'|'outdated'|'archived'; source:'user'|'agent'|'import'; version:number; share_team_id?:string; share_state?:'suggested'|'requested'; confirmed_at:string; confirmed_by:'user'|'agent'; created_at:string; updated_at:string; uses:number; author:string; avatar?:string; mine:boolean; can_edit:boolean; can_review:boolean; tokens:number; wrong:number; my_verdict?:'correct'|'outdated'; check?:{ state:'same'|'changed'|'gone'; anchors?:CodeCheck[] } }
export type MemoryList = { memories:ProjectMemory[]; projects:RuleProject[]; teams:{id:string;name:string;manager:boolean;weekly:boolean}[]; off:boolean; organize:MemoryOrganize; limit:number }
// MemorySuggestion is what a model would do with some memories. keep is the one
// that becomes the result, or the one of a conflict that seems to hold; cause
// is unused when the archive is suggested without a model.
export type SuggestionAction = 'merge' | 'rewrite' | 'split' | 'archive' | 'conflict' | 'rule' | 'share'
export type MemorySuggestion = { id:string; review_id:string; team_id?:string; project_key:string; action:SuggestionAction; memories:{id:string;version:number}[]; results?:MemoryContent[]; rule?:RuleSettings; reason?:string; cause?:'unused'; keep?:string; can_decide:boolean; created_at:string }
// MemoryReview is one run over the memories a person or a team has about a
// project; model and problem are for administrators.
export type MemoryReview = { id:string; team_id?:string; project_key:string; project:string; project_id:string; source:'user'|'agent'|'weekly'; status:'running'|'done'|'failed'; total:number; done:number; failed:number; created_at:string; updated_at:string; counts:{action:SuggestionAction;status:'pending'|'applied'|'ignored'|'stale';n:number}[]; by:string; avatar?:string; can_decide:boolean; model?:string; problem?:string }
// MemoryOrganize: reviews has the last run of each project and team; weekly is
// for the user's own memories.
export type MemoryOrganize = { available:boolean; model?:string; left:number; limit:number; suggestions:MemorySuggestion[]; reviews:MemoryReview[]; weekly:boolean }
// MemoryDetail: old_code has the lines of each place as they were, if known.
export type MemoryDetail = { memory:ProjectMemory; versions:(MemoryContent & { version:number; changed_by:string; created_at:string })[]|null; flags:{ username:string; verdict:'correct'|'outdated'; note?:string; created_at:string }[]|null; old_code:(string[]|null)[] }
export type ProjectDirStat = { path:string; file_count:number; size_bytes:number; noisy?:boolean; note?:string }
export type ProjectFileStat = { path:string; size_bytes:number; chunk_count:number; embedded_count:number; noisy?:boolean; noise_reason?:string }
export type ProjectInspect = { snapshot_id:string; model_id:string; file_count:number; storage_bytes:number; chunk_count:number; embedded_count:number; noisy_files:number; noisy_bytes:number; unembedded_count:number; ignore_patterns?:string[]; directories:ProjectDirStat[]; files:ProjectFileStat[] }
// Handover is what someone who leaves has that others may still need.
export type HandoverItem = { id:string; name:string; team_id?:string }
export type Handover = { teams:{ id:string; name:string; role:TeamRole; members:{ user_id:string; username:string; role:TeamRole }[] }[]; projects:HandoverItem[]; other_teams:HandoverItem[]; tokens:HandoverItem[]; failed?:{ name:string; error:string }[] }
export type AuditEvent = { id:string; actor_id:string; actor:string; action:string; target_type:string; target_id:string; result:string; team_id?:string; metadata?:Record<string,unknown>; created_at:string }
export type ModelCall = { id:string; operation_id:string; attempt:number; kind:'embedding'|'rerank'|'llm'; purpose:string; model:string; host?:string; username?:string; project:string; shared_with?:string[]; items:number; dimensions?:number; input_tokens:number; output_tokens:number; reasoning_tokens?:number; cached_tokens?:number; cost_usd?:number; duration_ms:number; status:'ok'|'failed'|'rate_limited'|'timeout'|'canceled'; http_status?:number; error?:string; created_at:string; has_content:boolean }
export type ModelCallTotals = { calls:number; input_tokens:number; output_tokens:number; reasoning_tokens:number; cached_tokens:number; cost_calls:number; cost_usd?:number }
export type ModelCallDetail = { call:ModelCall; operation_calls:number; can_view_content:boolean }
export type ModelCallContent = { request:string; response:string; code?:{path:string;start_line?:number;end_line?:number}[]; redacted:number; truncated?:boolean }
export type ModelLogSettings = { content:boolean; content_decided:boolean; full_code:boolean; days:number; content_days:number; viewers:{id:string;username:string}[]; missing:number; missing_at:string; usage:{call_bytes:number;content_bytes:number;oldest?:string} }
export type SystemSettings = SiteView & { registration_enabled:boolean; smtp_configured:boolean; ci_projects_enabled:boolean; signup_email_domains:string; update_check_enabled:boolean; usage_mode:'pending'|'personal'|'team'; team_create_open:boolean; org_rules_open:boolean }
export type OAuthSettings = { enabled:boolean; name:string; client_id:string; client_secret_set:boolean; redirect_uri:string; authorize_url:string; token_url:string; userinfo_url:string; scopes:string; auth_style:'basic'|'post'; id_field:string; username_field:string; email_field:string; auto_create:boolean; trust_email:boolean; only:boolean; team:string; unlinked:number }
export type NotifyType = 'bark'|'pushplus'|'serverchan'|'telegram'|'wecom'|'dingtalk'|'feishu'|'webhook'
export type NotifyChannel = { id:string; type:NotifyType; name:string; enabled:boolean; fields:Record<string,string>; secrets_set:string[]; target:string }
export type NotifySettings = { interval_hours:number; channels:NotifyChannel[] }
export type NotifyTest = { ok:boolean; detail?:string }
export type Announcement = { id:string; title:string; content:string; author:string; created_at:string; updated_at?:string }
export type RRFWeights = { lexical:number; structural:number; semantic:number }
export type MaskedApiKey = { id:string; masked:string }
export type RetrievalSettings = { version?:string; embedding_provider:string; embedding_url:string; embedding_model:string; embedding_dimensions:number; embedding_input_type:boolean; embedding_dimensions_field:string; vector_coarse_mode:string; vector_coarse_n:number; query_expansion:boolean; query_decompose:boolean; rrf_weights?:RRFWeights; reranker_enabled:boolean; reranker_model:string; reranker_top_k:number; reranker_separate:boolean; reranker_url:string; reranker_api_key:string; reranker_api_keys?:MaskedApiKey[]; enhancer_provider:string; enhancer_url:string; enhancer_model:string; summary_model:string; enhancer_overrides:string; summary_overrides:string; query_overrides:string; summary_budget:number; enhancer_providers:string[]; enhancer_reasoning_effort:string; enhancer_reasoning_tokens:number; embedding_api_key:string; enhancer_api_key:string; embedding_api_keys?:MaskedApiKey[]; enhancer_api_keys?:MaskedApiKey[]; organizer_enabled:boolean; organizer_separate:boolean; organizer_format:'openai'|'claude'|'gemini'; organizer_url:string; organizer_model:string; organizer_effort:''|'off'|'low'|'medium'|'high'|'xhigh'; organizer_output_tokens:number; organizer_daily_limit:number; organizer_api_key:string; organizer_api_keys?:MaskedApiKey[]; updated_at:string }
export type ConfigChange = { from:string; to:string }
export type ConfigRevision = { id:number; status:'applied'|'pending'|'rejected'; source:'console'|'agent'|'baseline'; action:string; actor:string; token_name?:string; reason?:string; changes:Record<string,ConfigChange>|null; keys_changed?:string[]; evidence?:string; created_at:string; applied_at?:string; decided_by?:string; keys_needed?:string[]; restorable:boolean }
export type ConfigRevisions = { version:string; stable:number; pending:ConfigRevision[]; history:ConfigRevision[] }
// ModelCheck: effort is how much the organizing model thought.
export type ModelCheck = { name:string; model:string; ok:boolean; ms:number; detail:string; effort?:string }
export type ModelTestResult = { ok:boolean; checks:ModelCheck[] }
export type AnalyticsHour = { hour:string; searches:number; avg_ms?:number; p50_ms?:number; p95_ms?:number; degraded?:number; degraded_rate:number; requests:number; ingest_bytes:number; ingest_blobs:number; cache_hits:number; cache_misses:number; cache_rate:number; inline_count?:number; inline_avg_ms?:number; inline_max_ms?:number }
export type Analytics = { generated_at:string; hours:AnalyticsHour[]; total_searches:number; total_degraded:number; total_requests:number; total_ingest_mb:number; cache_hit_rate:number }
