import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import type { AuthState } from '../nav'
import type { ApiToken, BceProject, ManagedProject, Passkey, QuotaStatus, User } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { ConfirmModal } from '../components/ConfirmModal'
import { QuotaBar } from '../components/QuotaBar'
import { useResource, waiting, type Resource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { bytes, formatDate, projectLabel } from '../lib/format'
import { AccessTokensPanel } from './AccessTokensPanel'
import { ChangeEmailModal } from './ChangeEmailModal'
import { PasskeysPanel } from './PasskeysPanel'
import { passkeysUsable } from '../lib/passkey'

export function AccountPage({auth,onAccount}:{auth:AuthState;onAccount:(change:Partial<AuthState>)=>void}){
  const {t,language}=useI18n()
  const {user,has_password}=auth
  const email=user.email
  const admin=user.role==='admin',canUsePasskeys=has_password&&passkeysUsable(auth.passkey_origin)
  const [changingEmail,setChangingEmail]=useState(false)
  // The account in `auth` dates from sign-in and may have changed elsewhere.
  const account=useResource(()=>api<AuthState>('/api/v1/me').then(v=>{onAccount(v);return v}),[onAccount])
  const quota=useResource(()=>admin?Promise.resolve(null):api<QuotaStatus>('/api/v1/me/quota'),[admin])
  const personal=useResource(()=>api<{token:string}>('/api/v1/me/ace-token').then(v=>v.token),[])
  const tokens=useResource(()=>api<{tokens:ApiToken[]}>('/api/v1/me/api-tokens').then(v=>v.tokens),[])
  const projects=useResource(()=>api<{projects:ManagedProject[]}>('/api/v1/me/managed-projects').then(v=>v.projects),[])
  const passkeys=useResource(()=>canUsePasskeys?api<{passkeys:Passkey[]}>('/api/v1/me/passkeys').then(v=>v.passkeys):Promise.resolve([]),[canUsePasskeys])
  if(waiting(account,quota,personal,tokens,projects,passkeys))return <Loading/>
  const onUser=(next:User)=>onAccount({user:next})
  return <>
    <PageHeader title={t('Account settings')} description={t('Local identity and session details.')}/>
    <Panel title={t('Profile')}>
      <div className="account-card">
        <span className="avatar large">{user.avatar_url?<img src={user.avatar_url} alt=""/>:user.username.slice(0,2).toUpperCase()}</span>
        <div>
          <h2>{user.linuxdo_username||user.username}{user.linuxdo_id!=null&&user.trust_level!=null&&<span className="trust-badge">Lv{user.trust_level}</span>}</h2>
          <p className="account-facts">{t('Role')}: <code className="inline-code">{t(user.role)}</code>
            <i aria-hidden="true">·</i>{t('Email')}: <span>{email||t('Not set')}</span>
            {has_password?<button type="button" className="text-link strong" onClick={()=>setChangingEmail(true)}>{t(email?'Change':'Add')}</button>
            :<small>{t('To change it, contact the administrator.')}</small>}
          </p>
          <small>{t('Created')} {formatDate(user.created_at,language)} · {t('Last active prefix')} {formatDate(user.last_active_at,language)}</small>
        </div>
      </div>
    </Panel>
    <div className="account-columns">
      <RetrievalPrefPanel user={user} onUser={onUser}/>
      <Panel title={t('Usage & limits')}>
        {admin?<p className="settings-intro">{t('Administrator accounts are not subject to quotas.')}</p>:<QuotaUsage quota={quota}/>}
        <AutoPurgeSection user={user} onUser={onUser}/>
      </Panel>
    </div>
    <AccessTokensPanel admin={admin} personal={personal} tokens={tokens} projects={projects}/>
    {canUsePasskeys&&<PasskeysPanel keys={passkeys}/>}
    {changingEmail&&<ChangeEmailModal current={email} domains={auth.email_domains} onClose={()=>setChangingEmail(false)}
      onChanged={changed=>{setChangingEmail(false);onUser(changed)}}/>}
  </>
}

function QuotaUsage({quota:{data:quota,error,reload}}:{quota:Resource<QuotaStatus|null>}){
  const {t}=useI18n()
  if(!quota)return <LoadError error={error} onRetry={reload}/>
  return <>
    <div className="quota-list">
      <QuotaBar label={t('Retrieval today')} used={quota.usage.retrieval} limit={quota.limits.daily_retrieval}/>
      <QuotaBar label={t('Enhance today')} used={quota.usage.enhance} limit={quota.limits.daily_enhance}/>
      <QuotaBar label={t('Uploads today')} used={quota.usage.upload} limit={quota.limits.daily_upload}/>
      <QuotaBar label={t('Storage')} used={quota.usage.storage_bytes} limit={quota.limits.storage_limit_mb*1048576} format={bytes}/>
    </div>
    <p className="quota-note">{t('Daily counters reset at midnight Beijing time. Storage is a standing limit.')}</p>
  </>
}

// RetrievalPrefPanel: per-user cap on how many tokens one MCP retrieval may
// return (PATCH /api/v1/me/settings); the server clamps every retrieval to it.
function RetrievalPrefPanel({user,onUser}:{user:User;onUser:(user:User)=>void}){
  const {t}=useI18n()
  const [value,setValue]=useState(user.max_output_tokens||6400)
  const [busy,setBusy]=useState(false)
  const [saved,setSaved]=useState(false)
  const [error,setError]=useState('')
  const save=async()=>{
    setBusy(true);setSaved(false);setError('')
    try{
      onUser((await api<{user:User}>('/api/v1/me/settings',{method:'PATCH',...jsonBody({max_output_tokens:value})})).user)
      setSaved(true)
    }catch(e){setError((e as Error).message)}
    finally{setBusy(false)}
  }
  return <Panel title={t('Retrieval preferences')}>
    <p className="settings-intro">{t('Cap on how many tokens a single retrieval may return to your MCP client.')}</p>
    <div className="pref-row">
      <span className="pref-label">{t('Max output per retrieval (tokens)')}</span>
      <div className="pref-controls">
        {saved&&<span className="pref-saved">{t('Configuration saved')}</span>}
        <input type="number" min={1600} max={24000} step={800} value={value} onChange={e=>{setValue(Number(e.target.value)||0);setSaved(false);setError('')}}/>
        <Button auto scale={.6} loading={busy} disabled={value<1600||value>24000} onClick={save}>{t('Save')}</Button>
      </div>
    </div>
    <ul className="pref-notes">
      <li>{t('Allowed range: 1600 – 24000. Default: 6400.')}</li>
      <li>{t('Lower: saves agent context; complex questions may return fewer fragments.')}</li>
      <li>{t('Higher: more complete retrievals; fills the context window faster.')}</li>
    </ul>
    {error&&<p className="form-error">{error}</p>}
  </Panel>
}

const PURGE_DAYS=[14,30,60,90]
type PurgePreview={projects:BceProject[];storage_bytes:number}

// AutoPurgeSection: background cleanup of projects with no retrieval
// for N days (new accounts start with the default on the quota page; PATCH /api/v1/me/settings auto_purge_days, 0 = off; the server
// sweeps hourly). It sits under the quota bars, so it stays one row tall and
// saves on change: switching on or picking a window that already catches
// projects first previews them and asks for confirmation.
function AutoPurgeSection({user,onUser}:{user:User;onUser:(user:User)=>void}){
  const {t}=useI18n()
  const days=user.auto_purge_days||0
  const [pending,setPending]=useState<{days:number;preview:PurgePreview}|null>(null)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const persist=async(next:number)=>{
    setBusy(true);setError('')
    try{
      onUser((await api<{user:User}>('/api/v1/me/settings',{method:'PATCH',...jsonBody({auto_purge_days:next})})).user)
      setPending(null)
    }catch(e){setError((e as Error).message)}
    finally{setBusy(false)}
  }
  const choose=async(next:number)=>{
    if(busy||next===days)return
    if(!next){void persist(0);return}
    setBusy(true);setError('')
    try{
      const preview=await api<PurgePreview>(`/api/v1/me/auto-purge/preview?days=${next}`)
      setBusy(false)
      if(preview.projects.length)setPending({days:next,preview})
      else void persist(next)
    }catch(e){setError((e as Error).message);setBusy(false)}
  }
  const names=(pending?.preview.projects||[]).map(p=>projectLabel(p.name,p.branch))
  return <div className="auto-purge">
    <div className="pref-row">
      <span className="pref-label">{t('Auto-clean idle projects')}</span>
      <div className="pref-controls">
        {/* Always visible so the windows are discoverable; while off they are
            dimmed and picking one switches cleanup on with that window. */}
        <div className={`purge-days${days?'':' off'}`} role="radiogroup" aria-label={t('Idle for')}>
          {PURGE_DAYS.map(d=><button key={d} type="button" role="radio" aria-checked={days===d} className={days===d?'active':''} disabled={busy} onClick={()=>void choose(d)}>{t('{n} days',{n:d})}</button>)}
        </div>
        <label className="toggle"><input type="checkbox" checked={days>0} disabled={busy} aria-label={t('Auto-clean idle projects')} onChange={e=>void choose(e.target.checked?60:0)}/><span/></label>
      </div>
    </div>
    <p className="quota-note">{t('Idle = no retrieval in the window (searching alone counts as active); a cleaned project re-indexes on its next search.')}</p>
    {error&&!pending&&<p className="form-error">{error}</p>}
    {pending&&<ConfirmModal
      title={t('Enable auto-clean')}
      target={names.length>5?t('{list} and {n} more',{list:names.slice(0,5).join(', '),n:names.length-5}):names.join(', ')}
      text={t('These projects (up to {size}) have had no retrieval for {n} days and will be permanently cleaned within the hour; each is re-indexed on its next search.',{n:pending.days,size:bytes(pending.preview.storage_bytes)})}
      confirmLabel={t('Enable')} danger busy={busy} error={error}
      onCancel={()=>{if(!busy){setPending(null);setError('')}}} onConfirm={()=>void persist(pending.days)}/>}
  </div>
}
