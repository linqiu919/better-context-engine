import { useEffect, useState } from 'react'
import { Button, Input, Select } from '@geist-ui/core'
import { ApiError, api, jsonBody } from '../api'
import type { GitPolicy, ManagedProject, Team } from '../types'
import { useI18n } from '../i18n'
import { BranchField, GitProbeBar, SYNC_INTERVALS, gitPolicyHint, syncIntervalLabel, useGitProbe } from './GitSyncModal'

// CreateBlockedModal tells the user cloud projects are switched off.
export function CreateBlockedModal({onClose}:{onClose:()=>void}){
  const {t}=useI18n()
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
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
