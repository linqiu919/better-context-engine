import type { AceProject } from '../types'

export function agentPayload(p:AceProject,query:string) {
  const request={information_request:query,max_output_length:0}
  if(p.source==='git')return {...request,repository_id:p.repository_id}
  // An explicit empty branch avoids legacy clients' closest-branch inference.
  return {...request,blobs:{checkpoint_id:p.snapshot_id},project_name:p.name,git:{branch:p.branch||'',worktree:Boolean(p.worktree)}}
}

// Keep choices compact. Only duplicate names/branches need a source qualifier;
// multiple projects from that source also get a short ordinal, never an ID/URL.
export function projectChoiceQualifier(p:AceProject,projects:AceProject[],sourceLabel:string):string {
  const matches=projects.filter(other=>other.name===p.name&&(other.branch||'')===(p.branch||''))
  if(matches.length<2)return ''
  const sameSource=matches.filter(other=>(other.source||'mcp')===(p.source||'mcp'))
  return sameSource.length<2?sourceLabel:`${sourceLabel} #${sameSource.findIndex(other=>projectKey(other)===projectKey(p))+1}`
}

export function projectKey(p:AceProject):string {
  return p.project_key || (p.source==='git' ? `git:${p.repository_id}` : `mcp:${JSON.stringify([p.owner_id||'',p.name,p.branch||''])}`)
}

export function projectPath(p:Pick<AceProject,'source'|'repository_id'|'name'|'branch'>, action=''):string {
  if(p.source==='git') {
    if(!p.repository_id)throw new Error('Missing repository ID')
    return `/api/v1/repositories/${encodeURIComponent(p.repository_id)}${action?`/${action}`:''}`
  }
  return `/api/v1/me/ace-projects/${encodeURIComponent(p.name)}${action?`/${action}`:''}${p.branch?`?branch=${encodeURIComponent(p.branch)}`:''}`
}

export function canInspect(p:AceProject):boolean {
  return Boolean(p.snapshot_id) && (p.source==='git' || (p.chunk_count>0 && p.embedded_count>=p.chunk_count))
}

export type SourceDraft = { name:string; remote_url:string; credential_username:string; credential_token:string }
const scpRemote = /^([a-z_][a-z0-9_.-]*)@(\[[^\]]+\]|[^\s/:@]+):(.+)$/i

export function isSSHRemote(remote:string):boolean {
  return /^ssh:\/\//i.test(remote.trim()) || scpRemote.test(remote.trim())
}

function validateGitRemote(remote:string) {
  const invalid=()=>new Error('Enter an HTTP, HTTPS or SSH Git URL without a password, query or fragment.')
  if(/[\x00-\x1f\x7f\\?#]/.test(remote))throw invalid()
  const scp=scpRemote.exec(remote)
  const address=scp?`ssh://${scp[1]}@${scp[2]}${scp[3].startsWith('/')?'':'/'}${scp[3]}`:remote
  // Require an explicit authority and path; URL otherwise repairs missing slashes/hosts.
  const parts=/^(https?|ssh):\/\/([^/]+)\/(.+)$/i.exec(address)
  if(!parts)throw invalid()
  // Match policy.go validPath/unambiguousEscapes using the original path,
  // before URL can normalize traversal segments. Spaces and Unicode are valid.
  const escapedPath=parts[3]
  for(const escape of escapedPath.matchAll(/%([0-9a-f]{2})?/gi)) {
    const byte=Number.parseInt(escape[1],16)
    if(!escape[1]||(byte!==32&&byte<128))throw invalid()
  }
  let path:string
  try {
    path=decodeURIComponent(escapedPath).replace(/\/$/,'')
    encodeURIComponent(path) // Reject unpaired surrogates, as Go requires valid UTF-8.
  } catch { throw invalid() }
  // These raw ASCII characters would be escaped by Go's URL.EscapedPath and
  // then rejected by unambiguousEscapes; RFC path punctuation stays allowed.
  if(/["`<>^|{}]/.test(escapedPath))throw invalid()
  const pathBytes=new TextEncoder().encode(path)
  if(!path||pathBytes.length>4096||pathBytes[1]===58||path.split('/').some(segment=>!segment||segment==='.'||segment==='..'))throw invalid()
  let url:URL
  try { url=new URL(address) } catch { throw invalid() }
  const ssh=url.protocol==='ssh:'
  if(!url.hostname||url.password||url.search||url.hash||!url.pathname.replace(/\//g,''))throw invalid()
  if(parts[2].includes('@')&&(!ssh||!/^[a-z_][a-z0-9_.-]*@[^@]+$/i.test(parts[2])))throw invalid()
  const host=parts[2].slice(parts[2].lastIndexOf('@')+1)
  if(/[\s/*\\?#@%'"`$;|&<>]/.test(host)||host.endsWith(':')||url.hostname.endsWith('.')||url.port==='0')throw invalid()
  if(!url.hostname.startsWith('[')&&!url.hostname.split('.').every(label=>/^[a-z0-9_](?:[a-z0-9_-]*[a-z0-9_])?$/i.test(label)))throw invalid()
}

export function sourcePayload(draft:SourceDraft, editing:boolean, clear:boolean) {
  const name=draft.name.trim()
  if(!name)throw new Error('Enter a display name.')
  return {name,...sourceConnectionPayload(draft,editing,clear)}
}

export function sourceConnectionPayload(draft:SourceDraft, editing:boolean, clear:boolean) {
  const remote=draft.remote_url.trim(),ssh=isSSHRemote(remote)
  // SSH reads its username from the remote (default git), never from this HTTP field.
  const payload:{ remote_url?:string; credential_username:string; credential_token?:string|null } = {credential_username:ssh?'':draft.credential_username.trim()}
  if(/^[a-z][a-z0-9+.-]*:\/\//i.test(payload.credential_username)||scpRemote.test(payload.credential_username))throw new Error('Enter your Git username, not the repository URL. For GitLab PATs, you can use oauth2.')
  if(!editing) {
    validateGitRemote(remote)
    payload.remote_url=remote
  }
  if(clear)payload.credential_token=null
  else if(draft.credential_token)payload.credential_token=draft.credential_token
  return payload
}

export const syncActive = (status?:string) => status==='queued'||status==='running'
export const syncLabel = (status?:string) => ({queued:'Queued',running:'Syncing',failed:'Sync failed',idle:'Ready',completed:'Completed',cancelled:'Cancelled'}[status||'']||status||'Awaiting first sync')
export const intervalLabel = (seconds:number) => ({0:'Manual only',300:'Every 5 minutes',900:'Every 15 minutes',3600:'Every hour'}[seconds]||'Manual only')
export const syncIntervals = [0,300,900,3600]
