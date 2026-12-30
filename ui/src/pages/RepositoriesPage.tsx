import { useEffect, useMemo, useState } from 'react'
import { Button, Input, Loading, Select } from '@geist-ui/core'
import { BookOpen, Box, Clock, Folder, GitBranch, Info, Plus, RefreshCw, Search, Settings, Shield, ShieldOff, Trash2 } from '@geist-ui/icons'
import { ApiError, api, jsonBody } from '../api'
import type { BceProject, GitPolicy, ManagedProject, ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Empty } from '../components/Empty'
import { Pagination } from '../components/Pagination'
import { ConfirmModal } from '../components/ConfirmModal'
import { usePaged } from '../hooks/usePaged'
import { useLeaving } from '../hooks/useLeaving'
import { useFitRows } from '../hooks/useFitRows'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { indexState, projectStatus } from '../lib/indexState'
import { idleBranches, idleSnoozed, snoozeIdle } from '../lib/idleBranches'
import { IdleBranchesModal } from '../components/IdleBranchesModal'
import { useGlide } from '../hooks/useGlide'
import { ProjectGuideModal } from '../components/ProjectGuideModal'
import { ProjectFilesDrawer } from '../components/ProjectFilesDrawer'
import { RowActions, type RowAction } from '../components/RowMenu'
import { BranchField, GitProbeBar, GitSyncModal, SYNC_INTERVALS, WebhookRevealModal, gitPolicyHint, syncIntervalLabel, useGitProbe } from '../components/GitSyncModal'
import { bytes, compact, formatDate, projectLabel } from '../lib/format'

type Source='all'|'mcp'|'managed'
const isManaged=(p:ProjectRow)=>p.kind==='managed'

// RepositoriesPage lists BCE projects — MCP projects archived from client
// checkpoints and managed projects published from CI, merged newest first:
// the user's own (with index status and actions) or, with `admin`, every
// project across users (with owner and coverage columns). PageContent keys
// the two variants apart, so switching between them remounts instead of
// showing one list under the other's columns.
export function RepositoriesPage({admin=false,refresh}:{admin?:boolean;refresh:number}){
  const {t,language}=useI18n()
  const [createBlocked,setCreateBlocked]=useState(false)
  // SSE refreshes reload in place; a failed reload keeps the current rows and
  // shows the error, rather than wiping the table into "no projects yet".
  const list=useResource(()=>Promise.all([
    api<{projects:BceProject[]}>(admin?'/api/v1/admin/ace-projects':'/api/v1/me/ace-projects'),
    api<{projects:ManagedProject[];create_enabled?:boolean;git_policy?:GitPolicy}>(admin?'/api/v1/admin/managed-projects':'/api/v1/me/managed-projects'),
  ]).then(([mcp,managed])=>({
    createEnabled:managed.create_enabled===true,
    gitPolicy:managed.git_policy,
    projects:([...mcp.projects,...managed.projects] as ProjectRow[]).sort((a,b)=>Date.parse(b.updated_at)-Date.parse(a.updated_at)),
  })),[admin,refresh])
  const projects=list.data?.projects
  const createEnabled=list.data?.createEnabled===true
  const gitPolicy=list.data?.gitPolicy
  const setProjects=(update:(ps:ProjectRow[]|undefined)=>ProjectRow[]|undefined)=>list.setData(cur=>cur?{...cur,projects:update(cur.projects)||cur.projects}:cur)
  // Client-side fuzzy name filter: the project list is already fully loaded,
  // so a case-insensitive substring match over it is instant and needs no API.
  const [query,setQuery]=useState('')
  const [source,setSource]=useState<Source>('all')
  const filtered=useMemo(()=>{
    const q=query.trim().toLowerCase()
    return (projects||[]).filter(p=>(source==='all'||(source==='managed')===isManaged(p))&&(!q||p.name.toLowerCase().includes(q)||(p.branch||'').toLowerCase().includes(q)))
  },[projects,query,source])
  const idle=useMemo(()=>admin?[]:idleBranches(projects||[]),[admin,projects])
  const idleDays=useMemo(()=>new Map(idle.map(b=>[b.project,b.days])),[idle])
  const [snoozed,setSnoozed]=useState(idleSnoozed)
  const [cleaning,setCleaning]=useState(false)
  const showIdle=idle.length>0&&!snoozed
  const rows=useLeaving<HTMLTableSectionElement>()
  // Page size follows the viewport height so the table fills the pane without a scrollbar.
  const fit=useFitRows(rows.ref,`${filtered.length}:${showIdle}`)
  const {page,setPage,paged,total,size}=usePaged(filtered,fit)
  const [filesProject,setFilesProject]=useState<ProjectRow|null>(null)
  const [guideProject,setGuideProject]=useState<ProjectRow|null>(null)
  const [gitModal,setGitModal]=useState<{project:ProjectRow;tab:'settings'|'history'}|null>(null)
  const [webhookReveal,setWebhookReveal]=useState<{id:string;title:string;secret:string}|null>(null)
  const [syncingID,setSyncingID]=useState('')
  const [actionError,setActionError]=useState('')
  const [protecting,setProtecting]=useState('')
  const [creating,setCreating]=useState(false)
  const [pendingDelete,setPendingDelete]=useState<ProjectRow|null>(null)
  const [deleting,setDeleting]=useState(false)
  const [deleteError,setDeleteError]=useState('')
  const rowKey=(p:ProjectRow)=>isManaged(p)?'managed:'+p.id:(p.owner_id||'')+p.name+'\n'+(p.branch||'')
  const closeDelete=()=>{if(deleting)return;setPendingDelete(null);setDeleteError('')}
  const confirmDelete=async()=>{
    if(!pendingDelete||deleting)return
    setDeleting(true);setDeleteError('')
    const gone=rowKey(pendingDelete)
    try{
      await api(projectPath(pendingDelete),{method:'DELETE'});setPendingDelete(null)
      rows.leave(gone,()=>{setProjects(ps=>ps&&ps.filter(p=>rowKey(p)!==gone));list.reload()})
    }
    catch(e){setDeleteError(t((e as Error).message))}
    finally{setDeleting(false)}
  }
  const removeIdle=async(p:ProjectRow)=>{
    await api(projectPath(p),{method:'DELETE'})
    setProjects(ps=>ps&&ps.filter(o=>rowKey(o)!==rowKey(p)))
  }
  // MCP rows are keyed by (name, branch), branch riding along as a query
  // param; managed rows by ID.
  const projectPath=(p:ProjectRow)=>isManaged(p)?`/api/v1/me/managed-projects/${encodeURIComponent(p.id||'')}`:`/api/v1/me/ace-projects/${encodeURIComponent(p.name)}${p.branch?`?branch=${encodeURIComponent(p.branch)}`:''}`
  const triggerSync=async(p:ProjectRow)=>{
    if(!p.id||syncingID)return
    setSyncingID(p.id);setActionError('')
    try{
      await api(`/api/v1/me/managed-projects/${encodeURIComponent(p.id)}/sync`,{method:'POST'})
      list.reload()
    }catch(e){setActionError(t((e as Error).message))}
    finally{setSyncingID('')}
  }
  // Empty snapshot_id = placeholder row while the first upload is in flight
  // (MCP), or a cloud project that has never been published.
  const indexStatus=(p:ProjectRow)=>{
    const s=projectStatus(p)
    return s?<span className={`status-pill ${s.tone}`} title={s.tone==='bad'?p.git?.last_error:undefined}><i className={`status-dot ${s.tone}`}/><em>{t(s.label)}{s.pct!==undefined&&` ${s.pct}%`}</em></span>:<>—</>
  }
  // Protection only stops agents. Branches they never delete need no switch.
  const toggleProtection=async(p:ProjectRow)=>{
    const key=rowKey(p)
    if(protecting)return
    setProtecting(key);setActionError('')
    try{
      await api(`/api/v1/me/ace-projects/${encodeURIComponent(p.name)}/protection${p.branch?`?branch=${encodeURIComponent(p.branch)}`:''}`,{method:'PUT',...jsonBody({protected:!p.protected})})
      setProjects(ps=>ps&&ps.map(o=>rowKey(o)===key?{...o,protected:!p.protected}:o))
    }catch(e){setActionError(t((e as Error).message))}
    finally{setProtecting('')}
  }
  const rowActions=(p:ProjectRow)=>{
    const git=isManaged(p)&&p.git,items:RowAction[]=[]
    const guide:RowAction={label:t('Connect'),icon:<BookOpen/>,onAction:()=>setGuideProject(p)}
    if(git)items.push({label:t('Sync'),icon:<RefreshCw/>,loading:syncingID===p.id,disabled:git.status==='syncing'||git.status==='queued'||syncingID===p.id,onAction:()=>void triggerSync(p)})
    if(isManaged(p)&&!git)items.push(guide)
    items.push({label:t('Files'),icon:<Folder/>,disabled:!p.snapshot_id,onAction:()=>setFilesProject(p)})
    if(git)items.push({label:t('Sync history'),icon:<Clock/>,onAction:()=>setGitModal({project:p,tab:'history'})},{label:t('Sync settings'),icon:<Settings/>,onAction:()=>setGitModal({project:p,tab:'settings'})},guide)
    if(!isManaged(p)&&!p.branch_protected)items.push({label:t(p.protected?'Unprotect':'Protect'),icon:p.protected?<ShieldOff/>:<Shield/>,title:t(p.protected?'Allow agents to delete this project':'Stop agents from deleting this project'),loading:protecting===rowKey(p),disabled:!!protecting,onAction:()=>void toggleProtection(p)})
    items.push({label:t('Delete'),icon:<Trash2/>,danger:true,disabled:rows.leaving===rowKey(p),onAction:()=>setPendingDelete(p)})
    return <RowActions items={items}/>
  }
  const indexing=(projects||[]).some(p=>['uploading','indexing'].includes(indexState(p).kind))
  if(!projects)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  return <>
    <PageHeader title={t(admin?'All projects':'My projects')} description={t(admin?'Every BCE-indexed project across users.':'Projects indexed by your BCE / MCP client, and cloud projects queried over HTTP.')}
      actions={admin?undefined:<Button auto scale={.7} type="secondary" icon={<Plus/>} onClick={()=>createEnabled?setCreating(true):setCreateBlocked(true)}>{t('New cloud project')}</Button>}/>
    <div className="page-toolbar">
      {!admin&&indexing&&<div className="page-hint"><Info size={14}/><span>{t('The first retrieval of each project indexes it in the background; larger projects take longer, please be patient.')}</span></div>}
      <SourceSwitch source={source} onChange={v=>{setSource(v);setPage(1)}}/>
      <label className="table-search">
        <Search size={13}/>
        <input value={query} onChange={e=>{setQuery(e.target.value);setPage(1)}} placeholder={t('Filter by project name')} aria-label={t('Filter by project name')}/>
      </label>
    </div>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {actionError&&<p className="form-error">{actionError}</p>}
    {showIdle&&<div className="idle-bar">
      <i className="status-dot warn"/>
      <p><strong>{t('Branches unused for more than 7 days: {n}.',{n:idle.length})}</strong>{language==='en'&&' '}{t('Other branches of the same projects are still in use.')}</p>
      <div><button type="button" className="text-link" onClick={()=>{snoozeIdle();setSnoozed(true)}}>{t('Don\'t remind me for 30 days')}</button>
      <Button auto scale={.7} type="secondary" onClick={()=>setCleaning(true)}>{t('Review and clean up')}</Button></div>
    </div>}
    <div className="data-table-wrap" role="region" tabIndex={0}>
      <table className={`data-table fixed-table card-table projects-table${admin?' all':''}`}>
        <thead><tr>
          <th>{t('Project')}</th>
          {admin&&<th>{t('Owner')}</th>}
          <th className="num">{t('Files')}</th>
          <th className="num wide-only">{t('Context chunks')}</th>
          {admin?<th className="num">{t('Vector coverage')}</th>:<th>{t('Index status')}</th>}
          <th className="num wide-only">{t('Storage')}</th>
          <th>{t('Last active')}</th>
          {!admin&&<th/>}
        </tr></thead>
        <tbody ref={rows.ref}>{paged.map(p=><tr key={rowKey(p)} data-key={rowKey(p)} className={rows.leaving===rowKey(p)?'row-leaving':undefined}>
          <td className="c-main"><div className="repo-name"><span className="repo-icon"><Box size={15}/></span><div>
            <span className="repo-title"><strong title={p.name}>{p.name}</strong>{isManaged(p)&&(p.git?<span className="source-badge git" title={t('Remote Git')}>Git</span>:<span className="source-badge" title={t('Push sync')}>Push</span>)}</span>
            {(p.branch||p.worktree||p.commit||p.protected)&&<small className="repo-meta">
              {p.branch&&<><GitBranch size={10}/><span title={p.branch}>{p.branch}</span></>}
              {p.worktree&&<span className="worktree-badge" title={t('Linked git worktree')}>worktree</span>}
              {(p.protected||p.branch_protected&&p.branch)&&<span className="protected-tag" title={t(p.protected?'You protected this project; agents cannot delete it.':'This branch is protected by default; agents cannot delete it.')}><Shield size={10}/>{t('Protected')}</span>}
              {idleDays.has(p)&&<span className="idle-tag">{t('{n}d unused',{n:idleDays.get(p)!})}</span>}
              {p.commit&&<code className="commit-sha" title={p.commit}>{p.commit.slice(0,7)}</code>}
            </small>}
          </div></div></td>
          {admin&&<td className="c-meta" title={p.owner_username}>{p.owner_username}</td>}
          <td className="num">{compact(p.file_count)}</td>
          <td className="num wide-only">{compact(p.chunk_count)}</td>
          {admin
            ?<td className="num c-side">{p.chunk_count?`${Math.floor(p.embedded_count/p.chunk_count*100)}%`:'—'}</td>
            :<td className="c-side">{indexStatus(p)}</td>}
          <td className="num wide-only">{bytes(p.storage_bytes)}</td>
          <td className={admin?'c-act':'c-meta'}>{formatDate(p.updated_at,language)}</td>
          {!admin&&<td className="c-act">{rowActions(p)}</td>}
        </tr>)}</tbody>
      </table>
      {projects.length===0&&<Empty title={t('No BCE projects yet.')} text={t('Run a search from your MCP client to index one, or create a cloud project.')}/>}
      {projects.length>0&&filtered.length===0&&(source==='managed'&&!query.trim()
        ?<Empty title={t('No cloud projects yet.')} text={t(admin?'Users have not created any cloud projects yet.':'Create one, then push and publish it with bce-agent --once.')}/>
        :source==='mcp'&&!query.trim()
          ?<Empty title={t('No MCP projects yet.')} text={t(admin?'Users have not indexed any MCP projects yet.':'Run a search from your MCP client to index one.')}/>
          :<Empty title={t('No projects match.')} text={t('Try a different keyword.')}/>)}
    </div>
    <Pagination total={total} page={page} onChange={setPage} size={size}/>
    {filesProject&&<ProjectFilesDrawer project={filesProject.name} branch={filesProject.branch} path={isManaged(filesProject)?`/api/v1/me/managed-projects/${encodeURIComponent(filesProject.id||'')}/files`:undefined} onClose={()=>setFilesProject(null)}/>}
    {guideProject&&<ProjectGuideModal project={guideProject} onClose={()=>setGuideProject(null)}/>}
    {gitModal&&<GitSyncModal key={`${gitModal.project.id}:${gitModal.tab}`} project={gitModal.project} policy={gitPolicy} initialTab={gitModal.tab} refresh={refresh} onClose={()=>setGitModal(null)} onSaved={updated=>{setGitModal(null);list.reload();if(updated.webhook_secret)setWebhookReveal({id:updated.id,title:projectLabel(updated.name,updated.branch),secret:updated.webhook_secret})}}/>}
    {webhookReveal&&<WebhookRevealModal projectID={webhookReveal.id} projectTitle={webhookReveal.title} secret={webhookReveal.secret} onClose={()=>setWebhookReveal(null)}/>}
    {createBlocked&&<CreateBlockedModal onClose={()=>setCreateBlocked(false)}/>}
    {creating&&<CreateManagedModal gitPolicy={gitPolicy} onClose={()=>setCreating(false)} onDisabled={()=>{list.setData(cur=>cur?{...cur,createEnabled:false}:cur);setCreating(false);setCreateBlocked(true)}} onCreated={p=>{setCreating(false);setQuery('');if(source==='mcp')setSource('all');list.reload();if(p.webhook_secret){setWebhookReveal({id:p.id,title:projectLabel(p.name,p.branch),secret:p.webhook_secret})}else if(!p.git){setGuideProject(p)}}} />}
    {cleaning&&<IdleBranchesModal branches={idle} rowKey={rowKey} remove={removeIdle} onClose={()=>{setCleaning(false);list.reload()}}/>}
    {pendingDelete&&<ConfirmModal
      title={t('Delete project')} target={projectLabel(pendingDelete.name,pendingDelete.branch)}
      text={t(isManaged(pendingDelete)
        ?(pendingDelete.git
          ?'The project, its remote Git sync settings/credentials and published index will be permanently erased; agents querying its project_id get "project not found".'
          :'The project and its published index will be permanently erased; agents querying its project_id get "project not found" and pushes to it fail.')
        :'All of its index data (snapshots, fragments, vectors) will be permanently erased and cannot be recovered; retrieval stops working until your client re-uploads the workspace on its next search.')}
      confirmLabel={t('Delete')} danger busy={deleting} error={deleteError}
      onCancel={closeDelete} onConfirm={confirmDelete}/>}
  </>
}

function SourceSwitch({source,onChange}:{source:Source;onChange:(v:Source)=>void}){
  const {t}=useI18n()
  const glide=useGlide<HTMLDivElement>('button',[source],{hover:false})
  const label:Record<Source,string>={all:'All',mcp:'MCP',managed:'Cloud'}
  return <div className="scope-switch glide source-switch" ref={glide.ref} role="group" aria-label={t('Project source')}>
    {glide.layer}
    {(['all','mcp','managed'] as const).map(v=><button key={v} type="button" className={source===v?'active':''} aria-pressed={source===v} onClick={()=>onChange(v)}>{t(label[v])}</button>)}
  </div>
}

// CreateBlockedModal tells the user cloud projects are switched off.
function CreateBlockedModal({onClose}:{onClose:()=>void}){
  const {t}=useI18n()
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('New cloud project')} onClick={e=>e.stopPropagation()}>
    <h3 className="modal-title-row">{t('New cloud project')}<span className="exp-badge">{t('Experimental')}</span></h3>
    <p className="modal-text">{t('Cloud projects are an experimental feature and are currently disabled. Contact an administrator to enable them in System settings.')}</p>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Got it')}</Button></div>
  </div></div>
}

function inferRepoName(rawURL:string){
  const clean=rawURL.trim().replace(/[?#].*$/,'').replace(/\/+$/,'').replace(/\.git$/i,'')
  const seg=clean.split('/').pop()||''
  return seg.slice(0,128)
}

// CreateManagedModal creates a cloud project using either Push sync (CI/CLI)
// or Remote Git sync (server-side shallow pull).
function CreateManagedModal({gitPolicy,onClose,onDisabled,onCreated}:{gitPolicy?:GitPolicy;onClose:()=>void;onDisabled:()=>void;onCreated:(p:ManagedProject)=>void}){
  const {t}=useI18n()
  const [mode,setMode]=useState<'push'|'git'>('push')
  const [name,setName]=useState('')
  const [branch,setBranch]=useState('main')
  const [remoteURL,setRemoteURL]=useState('')
  const [authType,setAuthType]=useState<'none'|'pat'>('none')
  const [token,setToken]=useState('')
  const [interval,setInterval]=useState(0)
  const [enableWebhook,setEnableWebhook]=useState(false)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const canGit=gitPolicy?.can_create_git===true
  const gitProbe=useGitProbe({
    remoteURL,
    authType,
    token,
    onSuccess:res=>{
      if(res.default_branch&&(!branch.trim()||branch==='main'||(res.branches.length>0&&!res.branches.includes(branch)))){
        setBranch(res.default_branch)
      }
    },
  })
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const onURLChange=(v:string)=>{
    setRemoteURL(v)
    if(!name.trim()){const inferred=inferRepoName(v);if(inferred)setName(inferred)}
  }
  const canSubmit=mode==='push'?Boolean(name.trim()):Boolean(canGit&&name.trim()&&remoteURL.trim()&&branch.trim()&&(authType==='none'||token.trim()))
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!canSubmit)return
    setBusy(true);setError('')
    const payload:Record<string,unknown>={name:name.trim(),branch:branch.trim()}
    if(mode==='git'){
      payload.git={
        remote_url:remoteURL.trim(),
        auth_type:authType,
        token:authType==='pat'?token.trim():'',
        sync_interval_min:interval,
        enable_webhook:enableWebhook,
      }
    }
    try{onCreated(await api<ManagedProject>('/api/v1/me/managed-projects',{method:'POST',...jsonBody(payload)}))}
    catch(err){
      if(err instanceof ApiError&&err.code==='ci_projects_disabled'){onDisabled();return}
      setError(t((err as Error).message));setBusy(false)
    }
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('New cloud project')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3 className="modal-title-row">{t('New cloud project')}<span className="exp-badge">{t('Experimental')}</span></h3>
    <div className="purge-days scope-choice modal-mode-switch" role="group" aria-label={t('Sync mode')}>
      <button type="button" className={mode==='push'?'active':''} aria-pressed={mode==='push'} onClick={()=>{setMode('push');setError('')}}>{t('Push sync')}</button>
      <button type="button" className={mode==='git'?'active':''} aria-pressed={mode==='git'} onClick={()=>{setMode('git');setError('')}}>{t('Remote Git')}</button>
    </div>
    {mode==='push'?<>
      <p className="modal-text">{t('Push sync: your CI or CLI pushes code and publishes each version atomically; agents query the published version over HTTP without granting BCE access to your Git repository.')}</p>
      <div className="modal-form">
        <Input crossOrigin="" width="100%" autoFocus autoComplete="off" value={name} onChange={e=>setName(e.target.value)}>{t('Project name')}</Input>
        <div>
          <Input crossOrigin="" width="100%" autoComplete="off" value={branch} onChange={e=>setBranch(e.target.value)}>{t('Branch')}</Input>
          <p className="modal-hint">{t('A label for the published branch; one cloud project per name and branch.')}</p>
        </div>
      </div>
    </>:!canGit?<>
      <p className="modal-text">{t('Only administrators can add remote Git projects until BCE_GIT_ALLOWED_HOSTS is configured.')}</p>
    </>:<>
      <p className="modal-text">{t('Remote Git: BCE shallowly pulls the target branch on demand, on schedule, or via webhook, and publishes each new commit atomically.')}</p>
      <div className="modal-form">
        <div>
          <Input crossOrigin="" width="100%" autoFocus autoComplete="off" placeholder={gitPolicy?.allow_http?'https://github.com/org/repo.git / http://192.168.x.x/org/repo.git':'https://github.com/org/repo.git'} value={remoteURL} onChange={e=>onURLChange(e.target.value)}>{t('Repository URL')}</Input>
          <p className="modal-hint">{gitPolicyHint(gitPolicy,t)}</p>
        </div>
        <div className="modal-field">
          <span>{t('Authentication')}</span>
          <div className="purge-days scope-choice" role="group">
            <button type="button" className={authType==='none'?'active':''} aria-pressed={authType==='none'} onClick={()=>setAuthType('none')}>{t('Public repository')}</button>
            <button type="button" className={authType==='pat'?'active':''} aria-pressed={authType==='pat'} onClick={()=>setAuthType('pat')}>{t('Access token (PAT)')}</button>
          </div>
        </div>
        {authType==='pat'&&<div>
          <Input.Password crossOrigin="" width="100%" autoComplete="new-password" placeholder={t('Read-only personal access token')} value={token} onChange={e=>setToken(e.target.value)}>{t('Access token')}</Input.Password>
          <p className="modal-hint">{t('Encrypted at rest and scoped to this repository origin only.')}</p>
        </div>}
        <GitProbeBar probing={gitProbe.probing} canProbe={gitProbe.canProbe} result={gitProbe.result} error={gitProbe.probeError} onProbe={()=>void gitProbe.probe()}/>
        <div className="modal-two-col">
          <Input crossOrigin="" width="100%" autoComplete="off" value={name} onChange={e=>setName(e.target.value)}>{t('Project name')}</Input>
          <BranchField value={branch} onChange={setBranch} branches={gitProbe.result?.branches||[]} defaultBranch={gitProbe.result?.default_branch} truncated={gitProbe.result?.truncated}/>
        </div>
        <div className="modal-field">
          <span>{t('Auto sync')}</span>
          <Select width="100%" value={String(interval)} onChange={v=>setInterval(Number(v))} aria-label={t('Auto sync')}>
            {SYNC_INTERVALS.map(m=><Select.Option key={m} value={String(m)}>{syncIntervalLabel(m,t)}</Select.Option>)}
          </Select>
        </div>
        <div className="modal-field">
          <span>Webhook</span>
          <div className="purge-days scope-choice" role="group">
            <button type="button" className={!enableWebhook?'active':''} aria-pressed={!enableWebhook} onClick={()=>setEnableWebhook(false)}>{t('Off')}</button>
            <button type="button" className={enableWebhook?'active':''} aria-pressed={enableWebhook} onClick={()=>setEnableWebhook(true)}>{t('Enable')}</button>
          </div>
          <p className="modal-hint">{t('Generate a secret for GitHub / Gitea / GitLab push webhooks to trigger sync immediately.')}</p>
        </div>
      </div>
    </>}
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={!canSubmit}>{t('Create')}</Button></div>
  </form></div>
}
