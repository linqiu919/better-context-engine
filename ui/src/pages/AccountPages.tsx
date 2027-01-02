import { useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { AuthState } from '../nav'
import type { ApiToken, BceProject, ManagedProject, Passkey, PersonalToken, QuotaStatus, User } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { useCheck } from '../hooks/useCheck'
import { whole } from '../lib/checks'
import { Avatar, Character, CHARACTERS, characterOf } from '../components/Avatar'
import { Panel } from '../components/Panel'
import { ConfirmModal } from '../components/ConfirmModal'
import { QuotaBar } from '../components/QuotaBar'
import { Segmented } from '../components/Segmented'
import { SettingRow, Toggle } from '../components/SettingRow'
import { useResource, waiting, type Resource } from '../hooks/useResource'
import { useCopy } from '../hooks/useCopy'
import { TextSwap } from '../components/TextSwap'
import { LoadError } from '../components/LoadError'
import { bytes, formatRecent, projectLabel } from '../lib/format'
import { AccessTokensPanel } from './AccessTokensPanel'
import { ChangeEmailModal } from './ChangeEmailModal'
import { ChangePasswordModal } from './ChangePasswordModal'
import { McpUsagePage } from './McpUsagePage'
import { PasskeysPanel } from './PasskeysPanel'
import { passkeysUsable } from '../lib/passkey'
import { useEscape } from '../hooks/useEscape'

type AccountProps={auth:AuthState;onAccount:(change:Partial<AuthState>)=>void}
// The account in `auth` dates from sign-in and may have changed elsewhere.
const useAccount=(onAccount:AccountProps['onAccount'])=>useResource(()=>api<AuthState>('/api/v1/me').then(v=>{onAccount(v);return v}),[onAccount])

export function ProfilePage({auth,onAccount}:AccountProps){
  const {t,language}=useI18n()
  const {user,has_password}=auth
  const canUsePasskeys=has_password&&passkeysUsable(auth.passkey_origin)
  const [picking,setPicking]=useState(false)
  const [changingEmail,setChangingEmail]=useState(false)
  const [changingPassword,setChangingPassword]=useState(false)
  const [signingOut,setSigningOut]=useState(false)
  const account=useAccount(onAccount)
  const passkeys=useResource(()=>canUsePasskeys?api<{passkeys:Passkey[]}>('/api/v1/me/passkeys').then(v=>v.passkeys):Promise.resolve([]),[canUsePasskeys])
  if(waiting(account,passkeys))return <Loading/>
  const onUser=(next:User)=>onAccount({user:next})
  const signOutOthers=async()=>{
    setSigningOut(true)
    try{const {signed_out:n}=await api<{signed_out:number}>('/api/v1/me/sessions',{method:'DELETE'});toast.ok(n?t('Signed out elsewhere: {n}',{n}):'This account is not signed in anywhere else.')}
    catch(e){toast.error((e as Error).message)}
    setSigningOut(false)
  }
  return <>
    <Panel title={t('Account')} flush>
      <SettingRow label={t('Avatar')}><div className="avatar-field"><Avatar user={user} large/><Button auto scale={.7} onClick={()=>setPicking(true)}>{t('Change')}</Button></div></SettingRow>
      <SettingRow label={t('Username')}><span>{user.linuxdo_username||user.username}{user.linuxdo_id!=null&&user.trust_level!=null&&<span className="trust-badge">Lv{user.trust_level}</span>}</span></SettingRow>
      <SettingRow label={t('Email')} hint={has_password?undefined:t('To change it, contact the administrator.')}><div className="email-field"><span>{user.email||t('Not set')}</span>{has_password&&<Button auto scale={.7} onClick={()=>setChangingEmail(true)}>{t(user.email?'Change':'Add')}</Button>}</div></SettingRow>
      {has_password&&<SettingRow label={t('Password')}><Button auto scale={.7} onClick={()=>setChangingPassword(true)}>{t('Change')}</Button></SettingRow>}
      <SettingRow label={t('Other devices')} hint={t('Signs this account out on every other device and browser.')}><Button auto scale={.7} loading={signingOut} onClick={()=>void signOutOthers()}>{t('Sign out all')}</Button></SettingRow>
      <SettingRow label={t('Role')}><span>{t(user.role)}</span></SettingRow>
      <SettingRow label={t('Created')}><span>{formatRecent(user.created_at,language)}</span></SettingRow>
    </Panel>
    {canUsePasskeys&&<PasskeysPanel keys={passkeys}/>}
    <Panel title={t('Preferences')} flush>
      <OutputLimitRow user={user} onUser={onUser}/>
      <AutoPurgeRow user={user} onUser={onUser}/>
      <MemoryRow user={user} onUser={onUser}/>
    </Panel>
    {picking&&<AvatarModal user={user} onClose={()=>setPicking(false)} onChanged={next=>{setPicking(false);onUser(next)}}/>}
    {changingPassword&&<ChangePasswordModal username={user.username} onClose={()=>setChangingPassword(false)} onChanged={()=>{setChangingPassword(false);toast.ok('Password changed')}}/>}
    {changingEmail&&<ChangeEmailModal current={user.email} domains={auth.email_domains} onClose={()=>setChangingEmail(false)} onChanged={next=>{setChangingEmail(false);onUser(next);toast.ok('Saved')}}/>}
  </>
}

// AvatarModal picks one of the built-in characters, or gives the default back.
function AvatarModal({user,onClose,onChanged}:{user:User;onClose:()=>void;onChanged:(user:User)=>void}){
  const {t}=useI18n()
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEscape(onClose)
  const pick=async(avatar:string)=>{
    if(busy)return
    setBusy(true);setError('')
    try{onChanged((await api<{user:User}>('/api/v1/me/settings',{method:'PATCH',...jsonBody({avatar})})).user)}
    catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  const chosen=characterOf(user.avatar_url)
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Choose an avatar')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Choose an avatar')}</h3>
    <div className="avatar-grid">{Object.keys(CHARACTERS).map(name=><button key={name} type="button" aria-label={name} aria-pressed={chosen===name} disabled={busy} onClick={()=>void pick(name)}><Character name={name}/></button>)}</div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} disabled={busy} onClick={()=>void pick('')}>{t('Use the default')}</Button><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
}

export function TokensPage({auth,onAccount}:AccountProps){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  const account=useAccount(onAccount)
  const personal=useResource(()=>api<PersonalToken>('/api/v1/me/ace-token'),[])
  const tokens=useResource(()=>api<{tokens:ApiToken[]}>('/api/v1/me/api-tokens').then(v=>v.tokens),[])
  const projects=useResource(()=>api<{projects:ManagedProject[]}>('/api/v1/me/managed-projects').then(v=>v.projects),[])
  if(waiting(account,personal,tokens,projects))return <Loading/>
  const {client}=auth,latest=`bce-tool@${client?.latest}`
  return <>
    {client?.outdated&&<div className="idle-bar"><i className="status-dot warn"/>
      <p><strong>{client.version?t('Your MCP client is version {v}; {latest} is available.',{v:client.version,latest:client.latest}):t('Your MCP client is an older version; {latest} is available.',{latest:client.latest})}</strong> {t('Change bce-tool to {pkg} in the MCP configuration, then restart the client.',{pkg:latest})}</p>
      <div><Button auto scale={.7} onClick={()=>copy(latest)}><TextSwap text={copied?t('Copied'):t('Copy')}/></Button></div>
    </div>}
    <AccessTokensPanel admin={auth.user.role==='admin'} personal={personal} tokens={tokens} projects={projects}/>
  </>
}

export function MyUsagePage({admin}:{admin:boolean}){
  const {t}=useI18n()
  const quota=useResource(()=>admin?Promise.resolve(null):api<QuotaStatus>('/api/v1/me/quota'),[admin])
  return <McpUsagePage ready={!waiting(quota)}>
    <Panel title={t('Today’s quota')}>{admin?<p className="settings-intro">{t('Administrator accounts are not subject to quotas.')}</p>:<QuotaUsage quota={quota}/>}</Panel>
  </McpUsagePage>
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

// MemoryRow turns project memories on or off for the user's agents.
function MemoryRow({user,onUser}:{user:User;onUser:(user:User)=>void}){
  const {t}=useI18n()
  const [busy,setBusy]=useState(false)
  const change=async(on:boolean)=>{
    setBusy(true)
    try{onUser((await api<{user:User}>('/api/v1/me/settings',{method:'PATCH',...jsonBody({memory_off:!on})})).user)}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  return <SettingRow label={t('Let my agents use memories')} hint={t('They save what the code does not tell, and get it back when a task needs it. Off keeps what is saved.')}>
    <Toggle label={t('Let my agents use memories')} checked={!user.memory_off} disabled={busy} onChange={on=>void change(on)}/>
  </SettingRow>
}

// OutputLimitRow: per-user cap on how many tokens one MCP retrieval may
// return (PATCH /api/v1/me/settings); the server clamps every retrieval to it.
function OutputLimitRow({user,onUser}:{user:User;onUser:(user:User)=>void}){
  const {t}=useI18n()
  const [value,setValue]=useState(user.max_output_tokens||6400)
  const [busy,setBusy]=useState(false)
  const check=useCheck({limit:whole(t,t('Max output per retrieval (tokens)'),value||'',1600,24000)})
  const save=async()=>{
    if(busy||!check.ok())return
    setBusy(true)
    try{
      onUser((await api<{user:User}>('/api/v1/me/settings',{method:'PATCH',...jsonBody({max_output_tokens:value})})).user)
      toast.ok('Saved')
    }catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  return <SettingRow error={check.of('limit')} label={t('Max output per retrieval (tokens)')} hint={t('What one retrieval may return to your MCP client: 1600 to 24000, 6400 by default. Less saves the agent’s context; more gives it more code to work from.')} changed={value!==(user.max_output_tokens||6400)}>
    <div className="setting-inline">
      <input className="setting-input short" type="number" aria-label={t('Max output per retrieval (tokens)')} aria-invalid={!!check.of('limit')||undefined} min={1600} max={24000} step={800} value={value||''} onChange={e=>{setValue(Number(e.target.value)||0)}}/>
      <Button auto scale={.6} loading={busy} disabled={value===(user.max_output_tokens||6400)} onClick={save}>{t('Save')}</Button>
    </div>
  </SettingRow>
}

const PURGE_DAYS=[0,14,30,60,90]
type PurgePreview={projects:BceProject[];storage_bytes:number}

// AutoPurgeRow: background cleanup of projects with no retrieval for N days
// (new accounts start with the default on the quota page; PATCH
// /api/v1/me/settings auto_purge_days, 0 = off; the server sweeps hourly). It
// saves on change: a window that already catches projects first previews them
// and asks for confirmation.
function AutoPurgeRow({user,onUser}:{user:User;onUser:(user:User)=>void}){
  const {t}=useI18n()
  const days=user.auto_purge_days||0
  const [pending,setPending]=useState<{days:number;preview:PurgePreview}|null>(null)
  const [busy,setBusy]=useState(false)
  const persist=async(next:number)=>{
    setBusy(true)
    try{
      onUser((await api<{user:User}>('/api/v1/me/settings',{method:'PATCH',...jsonBody({auto_purge_days:next})})).user)
      setPending(null)
    }catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  const choose=async(next:number)=>{
    if(busy||next===days)return
    if(!next){void persist(0);return}
    setBusy(true)
    try{
      const preview=await api<PurgePreview>(`/api/v1/me/auto-purge/preview?days=${next}`)
      setBusy(false)
      if(preview.projects.length)setPending({days:next,preview})
      else void persist(next)
    }catch(e){toast.error(e);setBusy(false)}
  }
  const names=(pending?.preview.projects||[]).map(p=>projectLabel(p.name,p.branch))
  return <SettingRow label={t('Auto-clean idle projects')} hint={t('Idle = no retrieval in the window (searching alone counts as active); a cleaned project re-indexes on its next search.')}>
    <Segmented large value={days} label={t('Auto-clean idle projects')} onChange={next=>void choose(next)} options={[...PURGE_DAYS,...PURGE_DAYS.includes(days)?[]:[days]].map(d=>[d,d?t('{n} days',{n:d}):t('Off')] as const)}/>
    {pending&&<ConfirmModal
      title={t('Enable auto-clean')}
      target={names.length>5?t('{list} and {n} more',{list:names.slice(0,5).join(', '),n:names.length-5}):names.join(', ')}
      text={t('These projects (up to {size}) have had no retrieval for {n} days and will be permanently cleaned within the hour; each is re-indexed on its next search.',{n:pending.days,size:bytes(pending.preview.storage_bytes)})}
      confirmLabel={t('Enable')} danger busy={busy}
      onCancel={()=>{if(!busy){setPending(null)}}} onConfirm={()=>void persist(pending.days)}/>}
  </SettingRow>
}
