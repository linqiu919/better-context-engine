import { useEffect, useState } from 'react'
import { Button, Input, Loading, Select } from '@geist-ui/core'
import { Check, Copy, Plus, Trash2 } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ApiScope, ApiToken, ManagedProject } from '../types'
import { useI18n } from '../i18n'
import { Panel } from '../components/Panel'
import { ConfirmModal } from '../components/ConfirmModal'
import { LoadError } from '../components/LoadError'
import { useCopy } from '../hooks/useCopy'
import { useResource } from '../hooks/useResource'
import { formatDate, projectLabel } from '../lib/format'

const SCOPES:ApiScope[]=['search','ingest']
const scopeLabel:Record<ApiScope,string>={search:'Search',ingest:'Push'}
const LIFETIMES=[0,30,90,365]

// ApiTokensPanel manages restricted "bcek_" tokens: several per account,
// each limited to search and/or push, optionally to some managed projects,
// optionally expiring, and revocable one by one. They only reach managed
// projects; MCP clients keep the personal token above.
export function ApiTokensPanel(){
  const {t,language}=useI18n()
  const tokens=useResource(()=>api<{tokens:ApiToken[]}>('/api/v1/me/api-tokens').then(v=>v.tokens),[])
  const projects=useResource(()=>api<{projects:ManagedProject[]}>('/api/v1/me/managed-projects').then(v=>v.projects),[])
  const [creating,setCreating]=useState(false)
  const [created,setCreated]=useState<string|null>(null)
  const [pendingRevoke,setPendingRevoke]=useState<ApiToken|null>(null)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  // A deleted project stays in the whitelist on purpose: dropping it could
  // empty the list, and an empty list grants every managed project.
  const projectName=(id:string)=>{const p=projects.data?.find(p=>p.id===id);return p?projectLabel(p.name,p.branch):projects.data?t('Deleted project'):id}
  const revoke=async()=>{
    if(!pendingRevoke||busy)return
    setBusy(true);setError('')
    try{await api(`/api/v1/me/api-tokens/${encodeURIComponent(pendingRevoke.id)}`,{method:'DELETE'});setPendingRevoke(null);tokens.reload()}
    catch(e){setError(t((e as Error).message))}
    finally{setBusy(false)}
  }
  const list=tokens.data
  return <Panel title={t('API tokens')} actions={<Button auto scale={.6} icon={<Plus/>} onClick={()=>setCreating(true)}>{t('New token')}</Button>}>
    <p className="settings-intro">{t('Restricted, revocable tokens for CI, CLI and agents that access cloud projects. MCP clients keep using the personal BCE token.')}</p>
    {list&&tokens.error&&<LoadError error={tokens.error} onRetry={tokens.reload}/>}
    {!list?tokens.error?<LoadError error={tokens.error} onRetry={tokens.reload}/>:<Loading/>
    :list.length===0?<p className="settings-intro">{t('No API tokens yet.')}</p>
    :<div className="data-table-wrap" role="region" tabIndex={0}>
      <table className="data-table token-table">
        <thead><tr><th>{t('Name')}</th><th>{t('Token')}</th><th>{t('Scopes')}</th><th>{t('Projects')}</th><th>{t('Expires')}</th><th>{t('Last used')}</th><th/></tr></thead>
        <tbody>{list.map(tok=><tr key={tok.id}>
          <td><strong>{tok.name}</strong><small className="token-created">{t('Created')} {formatDate(tok.created_at,language)}</small></td>
          <td><code className="inline-code">{tok.token_prefix}…</code></td>
          <td><div className="scope-pills">{tok.scopes.map(s=><span key={s} className={`scope-pill ${s}`}>{t(scopeLabel[s])}</span>)}</div></td>
          <td>{tok.project_ids.length?tok.project_ids.map(projectName).join(', '):t('All cloud projects')}</td>
          <td>{!tok.expires_at?t('Never'):Date.parse(tok.expires_at)<=Date.now()?<span className="status-pill warn"><i className="status-dot warn"/><em>{t('Expired')}</em></span>:formatDate(tok.expires_at,language)}</td>
          <td>{tok.last_used_at?formatDate(tok.last_used_at,language):'—'}</td>
          <td><div className="row-actions"><Button auto scale={.62} type="error" ghost icon={<Trash2/>} onClick={()=>{setError('');setPendingRevoke(tok)}}>{t('Revoke')}</Button></div></td>
        </tr>)}</tbody>
      </table>
    </div>}
    {creating&&<CreateTokenModal projects={projects.data||[]} projectsError={projects.error} onRetryProjects={projects.reload} onClose={()=>setCreating(false)} onCreated={plain=>{setCreating(false);setCreated(plain);tokens.reload()}}/>}
    {created&&<TokenRevealModal token={created} onClose={()=>setCreated(null)}/>}
    {pendingRevoke&&<ConfirmModal
      title={t('Revoke API token')} target={pendingRevoke.name}
      text={t('Every CI job, CLI script or agent using this token is rejected immediately. This cannot be undone.')}
      confirmLabel={t('Revoke')} danger busy={busy} error={error}
      onCancel={()=>{if(!busy){setPendingRevoke(null);setError('')}}} onConfirm={()=>void revoke()}/>}
  </Panel>
}

function CreateTokenModal({projects,projectsError,onRetryProjects,onClose,onCreated}:{projects:ManagedProject[];projectsError:string;onRetryProjects:()=>void;onClose:()=>void;onCreated:(token:string)=>void}){
  const {t}=useI18n()
  const [name,setName]=useState('')
  const [scopes,setScopes]=useState<ApiScope[]>(['search'])
  const [projectIDs,setProjectIDs]=useState<string[]>([])
  const [days,setDays]=useState(90)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const toggle=(s:ApiScope)=>setScopes(cur=>cur.includes(s)?cur.filter(v=>v!==s):[...cur,s])
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!name.trim()||!scopes.length)return
    setBusy(true);setError('')
    try{
      const v=await api<{token:string}>('/api/v1/me/api-tokens',{method:'POST',...jsonBody({name:name.trim(),scopes,project_ids:projectIDs,expires_days:days})})
      onCreated(v.token)
    }catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('New API token')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('New API token')}</h3>
    <div className="modal-form">
      <Input crossOrigin="" width="100%" autoFocus autoComplete="off" placeholder={t('e.g. GitHub Actions')} value={name} onChange={e=>setName(e.target.value)}>{t('Name')}</Input>
      <div className="modal-field">
        <span>{t('Scopes')}</span>
        <div className="purge-days scope-choice" role="group" aria-label={t('Scopes')}>
          {SCOPES.map(s=><button key={s} type="button" aria-pressed={scopes.includes(s)} className={scopes.includes(s)?'active':''} onClick={()=>toggle(s)}>{t(scopeLabel[s])}</button>)}
        </div>
        <p className="modal-hint">{t('Search: retrieval and prompt enhancement. Push: upload and publish via CI or CLI.')}</p>
      </div>
      <div className="modal-field">
        <span>{t('Projects')}</span>
        <Select width="100%" multiple value={projectIDs} placeholder={t('All cloud projects')} disabled={!projects.length} onChange={v=>setProjectIDs(Array.isArray(v)?v:[v])} aria-label={t('Projects')}>
          {projects.map(p=><Select.Option key={p.id} value={p.id}>{projectLabel(p.name,p.branch)}</Select.Option>)}
        </Select>
        {projectsError&&<LoadError error={projectsError} onRetry={onRetryProjects}/>}
        <p className="modal-hint">{t('Leave empty to cover every cloud project you own, including future ones.')}</p>
      </div>
      <div className="modal-field">
        <span>{t('Expires')}</span>
        <Select width="100%" value={String(days)} onChange={v=>setDays(Number(v))} aria-label={t('Expires')}>
          {LIFETIMES.map(d=><Select.Option key={d} value={String(d)}>{d?t('{n} days',{n:d}):t('Never')}</Select.Option>)}
        </Select>
      </div>
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={!name.trim()||!scopes.length}>{t('Create')}</Button></div>
  </form></div>
}

// TokenRevealModal shows a new token's plaintext once; only its hash is kept.
function TokenRevealModal({token,onClose}:{token:string;onClose:()=>void}){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  return <div className="modal-backdrop"><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Copy your API token')}>
    <h3>{t('Copy your API token')}</h3>
    <p className="modal-text">{t('This is the only time the token is shown. Store it in your CI secrets, CLI environment, or agent configuration now.')}</p>
    <div className="token-row token-reveal">
      <code className="inline-code">{token}</code>
      <button type="button" className="icon-button" onClick={()=>copy(token)} aria-label={t('Copy token')} title={t(copied?'Copied':'Copy token')}>{copied?<Check size={14}/>:<Copy size={14}/>}</button>
      {copied&&<small className="token-copied">{t('Copied')}</small>}
    </div>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Done')}</Button></div>
  </div></div>
}
