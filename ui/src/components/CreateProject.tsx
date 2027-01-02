import { useState } from 'react'
import { Select } from './Select'
import { Button } from './Button'
import { ApiError, api, jsonBody } from '../api'
import type { GitPolicy, ManagedProject, Team } from '../types'
import { useI18n } from '../i18n'
import { TextField } from './Field'
import { useCheck } from '../hooks/useCheck'
import { need, needAddress, needSecret } from '../lib/checks'
import { Segmented } from './Segmented'
import { BranchField, GitProbeBar, SYNC_INTERVALS, gitPolicyHint, syncIntervalLabel, useGitProbe } from './GitSyncModal'
import { useEscape } from '../hooks/useEscape'

// CreateBlockedModal tells the user cloud projects are switched off.
export function CreateBlockedModal({onClose}:{onClose:()=>void}){
  const {t}=useI18n()
  useEscape(onClose)
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('New cloud project')} onClick={e=>e.stopPropagation()}>
    <h3 className="modal-title-row">{t('New cloud project')}<span className="exp-badge">{t('Experimental')}</span></h3>
    <p className="modal-text">{t('Cloud projects are an experimental feature and are currently disabled. Contact an administrator to enable them in Settings › General.')}</p>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Got it')}</Button></div>
  </div></div>
}

function inferRepoName(rawURL:string){
  const clean=rawURL.trim().replace(/[?#].*$/,'').replace(/\/+$/,'').replace(/\.git$/i,'')
  const seg=clean.split('/').pop()||''
  return seg.slice(0,128)
}

// CreateManagedModal creates a cloud project using either Push sync (CI/CLI)
// or Remote Git sync (server-side shallow pull), for the user or a team.
export function CreateManagedModal({team,gitPolicy,onClose,onDisabled,onCreated}:{team?:Team;gitPolicy?:GitPolicy;onClose:()=>void;onDisabled:()=>void;onCreated:(p:ManagedProject)=>void}){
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
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const onURLChange=(v:string)=>{
    setRemoteURL(v)
    if(!name.trim()){const inferred=inferRepoName(v);if(inferred)setName(inferred)}
  }
  const git=mode==='git'
  const check=useCheck({
    name:need(t,t('Project name'),name),
    url:git&&needAddress(t,t('Repository URL'),remoteURL),
    token:git&&authType==='pat'&&needSecret(t,t('Access token'),token.trim()),
    branch:git&&need(t,t('Branch'),branch),
  })
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||git&&!canGit||!check.ok())return
    setBusy(true);setError('')
    const payload:Record<string,unknown>={name:name.trim(),branch:branch.trim(),team_id:team?.id}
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
    {team&&<p className="modal-team">{t('Belongs to {team}; its {n} members can view and search the code.',{team:team.name,n:team.members})}</p>}
    <div className="modal-mode-switch"><Segmented large value={mode} label={t('Sync mode')} onChange={next=>{setMode(next);setError('');check.clear()}} options={[['push',t('Push sync')],['git',t('Remote Git')]] as const}/></div>
    {mode==='push'?<>
      <p className="modal-text">{t('Push sync: your CI or CLI pushes code and publishes each version atomically; agents query the published version over HTTP without granting BCE access to your Git repository.')}</p>
      <div className="modal-form">
        <TextField autoFocus label={t('Project name')} value={name} onChange={setName} error={check.of('name')}/>
        <TextField optional label={t('Branch')} placeholder="main" value={branch} onChange={setBranch} hint={t('A label for the published branch; one cloud project per name and branch.')}/>
      </div>
    </>:!canGit?<>
      <p className="modal-text">{t('Only administrators can add remote Git projects until BCE_GIT_ALLOWED_HOSTS is configured.')}</p>
    </>:<>
      <p className="modal-text">{t('Remote Git: BCE shallowly pulls the target branch on demand, on schedule, or via webhook, and publishes each new commit atomically.')}</p>
      <div className="modal-form">
        <TextField autoFocus label={t('Repository URL')} placeholder={gitPolicy?.allow_http?'https://github.com/org/repo.git / http://192.168.x.x/org/repo.git':'https://github.com/org/repo.git'} value={remoteURL} onChange={onURLChange} error={check.of('url')} hint={gitPolicyHint(gitPolicy,t)}/>
        <div className="modal-field">
          <span>{t('Authentication')}</span>
          <div className="scope-choice" role="group">
            <button type="button" className={authType==='none'?'active':''} aria-pressed={authType==='none'} onClick={()=>setAuthType('none')}>{t('Public repository')}</button>
            <button type="button" className={authType==='pat'?'active':''} aria-pressed={authType==='pat'} onClick={()=>setAuthType('pat')}>{t('Access token (PAT)')}</button>
          </div>
        </div>
        {authType==='pat'&&<TextField secret label={t('Access token')} placeholder={t('Read-only personal access token')} value={token} onChange={setToken} error={check.of('token')} hint={t('Encrypted at rest and scoped to this repository origin only.')}/>}
        <GitProbeBar probing={gitProbe.probing} canProbe={gitProbe.canProbe} result={gitProbe.result} error={gitProbe.probeError} onProbe={()=>void gitProbe.probe()}/>
        <div className="modal-two-col">
          <TextField label={t('Project name')} value={name} onChange={setName} error={check.of('name')}/>
          <BranchField error={check.of('branch')} value={branch} onChange={setBranch} branches={gitProbe.result?.branches||[]} defaultBranch={gitProbe.result?.default_branch} truncated={gitProbe.result?.truncated}/>
        </div>
        <div className="modal-field">
          <span>{t('Auto sync')}</span>
          <Select field label={t('Auto sync')} value={String(interval)} options={SYNC_INTERVALS.map(m=>[String(m),syncIntervalLabel(m,t)])} onChange={v=>setInterval(Number(v))}/>
        </div>
        <div className="modal-field">
          <span>Webhook</span>
          <div className="scope-choice" role="group">
            <button type="button" className={!enableWebhook?'active':''} aria-pressed={!enableWebhook} onClick={()=>setEnableWebhook(false)}>{t('Off')}</button>
            <button type="button" className={enableWebhook?'active':''} aria-pressed={enableWebhook} onClick={()=>setEnableWebhook(true)}>{t('Enable')}</button>
          </div>
          <p className="modal-hint">{t('Generate a secret for GitHub / Gitea / GitLab push webhooks to trigger sync immediately.')}</p>
        </div>
      </div>
    </>}
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={git&&!canGit}>{t('Create')}</Button></div>
  </form></div>
}
