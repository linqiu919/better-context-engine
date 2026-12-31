import { useEffect, useRef, useState } from 'react'
import { Button, Input, Loading, Select } from '@geist-ui/core'
import { Key, LogOut, Mail, Pause, Play, Sliders, UserPlus } from '../icons'
import { api, jsonBody } from '../api'
import type { Handover, QuotaSettings, Role, User } from '../types'
import { useI18n } from '../i18n'
import { Avatar } from '../components/Avatar'
import { PageHeader } from '../components/PageHeader'
import { RowActions } from '../components/RowMenu'
import { Status } from '../components/Status'
import { Empty } from '../components/Empty'
import { Pagination } from '../components/Pagination'
import { ConfirmModal } from '../components/ConfirmModal'
import { DisableModal, handoverPath } from '../components/HandoverModal'
import { usePaged } from '../hooks/usePaged'
import { useFitRows } from '../hooks/useFitRows'
import { bytes, formatDate } from '../lib/format'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'

const QUOTA_OVERRIDE_KEYS=[
  'quota_storage_mb',
  'quota_daily_retrieval',
  'quota_daily_enhance',
  'quota_daily_upload',
  'rpm_retrieval',
  'rpm_upload',
  'rpm_enhance',
] as const

type QuotaOverrideKey = typeof QUOTA_OVERRIDE_KEYS[number]

function effectiveLimits(user:User,defaults:QuotaSettings):QuotaSettings{
  return {
    storage_limit_mb: user.quota_storage_mb||defaults.storage_limit_mb,
    daily_retrieval: user.quota_daily_retrieval||defaults.daily_retrieval,
    daily_enhance: user.quota_daily_enhance||defaults.daily_enhance,
    daily_upload: user.quota_daily_upload||defaults.daily_upload,
    rpm_retrieval: user.rpm_retrieval||defaults.rpm_retrieval,
    rpm_upload: user.rpm_upload||defaults.rpm_upload,
    rpm_enhance: user.rpm_enhance||defaults.rpm_enhance,
  }
}

function hasCustomQuota(user:User):boolean{
  return QUOTA_OVERRIDE_KEYS.some(k=>(user[k]||0)>0)
}

function customQuotaSummary(user:User,t:(k:string)=>string):string{
  const items:string[]=[]
  if(user.quota_storage_mb)items.push(`${t('Storage limit (MB)')}: ${user.quota_storage_mb}`)
  if(user.quota_daily_retrieval)items.push(`${t('Daily retrieval')}: ${user.quota_daily_retrieval}`)
  if(user.quota_daily_enhance)items.push(`${t('Daily enhance')}: ${user.quota_daily_enhance}`)
  if(user.quota_daily_upload)items.push(`${t('Daily upload')}: ${user.quota_daily_upload}`)
  if(user.rpm_retrieval)items.push(`${t('Retrieval RPM')}: ${user.rpm_retrieval}`)
  if(user.rpm_upload)items.push(`${t('Upload RPM')}: ${user.rpm_upload}`)
  if(user.rpm_enhance)items.push(`${t('Enhance RPM')}: ${user.rpm_enhance}`)
  return items.join(' · ')
}

// UsersPage (admin): accounts with today's usage against their effective limits
// (per-user overrides layered on top of deployment defaults); filter and paging
// are client-side.
export function UsersPage(){
  const {t,language}=useI18n()
  const list=useResource(()=>api<{users:User[];limits:QuotaSettings}>('/api/v1/admin/users'),[])
  const users=list.data?.users??null,limits=list.data?.limits??null
  const [query,setQuery]=useState('')
  const q=query.trim().toLowerCase()
  const visible=q?(users||[]).filter(u=>u.username.toLowerCase().includes(q)||(u.linuxdo_username||'').toLowerCase().includes(q)):(users||[])
  // Page size follows the viewport height so the table fills the pane without a scrollbar.
  const body=useRef<HTMLTableSectionElement>(null)
  const fit=useFitRows(body,visible.length)
  const userPager=usePaged(visible,fit)
  useEffect(()=>userPager.setPage(1),[q])
  const load=list.reload
  // One enable/disable at a time per row; a failure is shown, not swallowed.
  const [toggling,setToggling]=useState<string|null>(null)
  const [toggleError,setToggleError]=useState('')
  const [leaving,setLeaving]=useState<{user:User;has:Handover}|null>(null)
  const act=async(user:User,run:()=>Promise<void>)=>{
    if(toggling)return
    setToggling(user.id);setToggleError('')
    try{await run()}
    catch(e){setToggleError(`${user.username}: ${t((e as Error).message)}`)}
    finally{setToggling(null)}
  }
  const enable=(user:User)=>act(user,async()=>{await api(`/api/v1/admin/users/${user.id}`,{method:'PATCH',...jsonBody({disabled:false})});load()})
  const handOver=(user:User)=>act(user,async()=>setLeaving({user,has:await api<Handover>(handoverPath(user.id))}))
  const [editingEmail,setEditingEmail]=useState<User|null>(null)
  const [editingQuota,setEditingQuota]=useState<User|null>(null)
  const [pendingReset,setPendingReset]=useState<User|null>(null)
  const [resetting,setResetting]=useState(false)
  const [resetError,setResetError]=useState('')
  const confirmReset=async()=>{
    if(!pendingReset||resetting)return
    setResetting(true);setResetError('')
    try{await api(`/api/v1/admin/users/${pendingReset.id}/reset-quota`,{method:'POST'});setPendingReset(null);load()}
    catch(e){setResetError((e as Error).message)}
    finally{setResetting(false)}
  }
  const [creating,setCreating]=useState(false)
  if(!users)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  return <>
    <PageHeader title={t('User management')} description={t('Local accounts, repository ownership and retrieval usage.')}
      actions={<>
        <Input crossOrigin="" scale={0.75} clearable placeholder={t('Filter by username')} aria-label={t('Filter by username')} value={query} onChange={e=>setQuery(e.target.value)}/>
        <Button auto scale={0.75} type="secondary" icon={<UserPlus/>} onClick={()=>setCreating(true)}>{t('New user')}</Button>
      </>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {toggleError&&<p className="form-error">{toggleError}</p>}
    <div className="data-table-wrap" role="region" tabIndex={0}>
      <table className="data-table fixed-table card-table users-table">
        <thead><tr>
          <th>{t('User')}</th>
          <th className="wide-only">{t('Role')}</th>
          <th>{t('Status')}</th>
          <th className="wide-only num">{t('Projects')}</th>
          <th>{t('Storage')}</th>
          <th>{t('Today usage')}</th>
          <th className="mid-only">{t('Last active')}</th>
          <th/>
        </tr></thead>
        <tbody ref={body}>{userPager.paged.map(user=>{
          const eff=limits?effectiveLimits(user,limits):null
          const custom=user.role!=='admin'&&hasCustomQuota(user)
          return <tr key={user.id}>
            <td className="c-main"><div className="user-cell">
              <Avatar user={user}/>
              <div><div className="cell-line"><strong title={user.username}>{user.username}</strong>
              {user.linuxdo_id!=null&&<span className="linuxdo-badge" title={`LinuxDo: ${user.linuxdo_username||''} · Lv${user.trust_level||0}`}><img src="/linuxdo.svg" alt="LinuxDo"/>Lv{user.trust_level||0}</span>}
              {custom&&<span className="custom-quota-badge" title={customQuotaSummary(user,t)}>{t('Custom quota')}</span>}
              </div><small title={user.email}>{user.email||t('No email')}</small></div>
            </div></td>
            <td className="wide-only">{t(user.role)}</td>
            <td className="c-side"><Status value={user.disabled?'disabled':'healthy'}/></td>
            <td className="wide-only num">{user.repositories||0}</td>
            <td>{user.role==='admin'||!eff?bytes(user.storage_bytes||0):`${bytes(user.storage_bytes||0)} / ${eff.storage_limit_mb} MB`}</td>
            <td className="c-meta">{user.role==='admin'||!eff
              ?<span className="quota-exempt">{t('Unlimited')}</span>
              :<div className="usage-mini">
                <span title={t('Retrieval today')}><i className="dot-retrieval"/>{user.retrieval_today||0}/{eff.daily_retrieval}</span>
                <span title={t('Enhance today')}><i className="dot-enhance"/>{user.enhance_today||0}/{eff.daily_enhance}</span>
                <span title={t('Uploads today')}><i className="dot-upload"/>{user.upload_today||0}/{eff.daily_upload}</span>
              </div>}</td>
            <td className="mid-only">{formatDate(user.last_active_at,language)}</td>
            <td className="c-act"><RowActions max={2} items={[
              {label:t('Email'),icon:<Mail/>,onAction:()=>setEditingEmail(user)},
              ...(user.role==='admin'?[]:[
                ...(limits?[{label:t('Quota'),icon:<Sliders/>,onAction:()=>setEditingQuota(user)}]:[]),
                {label:t('Reset'),icon:<Key/>,onAction:()=>{setPendingReset(user);setResetError('')}},
                {label:t(user.disabled?'Enable':'Disable'),icon:user.disabled?<Play/>:<Pause/>,disabled:!!toggling,onAction:()=>void(user.disabled?enable(user):handOver(user))},
                ...(user.disabled?[{label:t('Handover'),icon:<LogOut/>,disabled:!!toggling,onAction:()=>void handOver(user)}]:[]),
              ]),
            ]}/></td>
          </tr>
        })}</tbody>
      </table>
      {visible.length===0&&<Empty title={t('No matching users.')} text={t('Try a different keyword.')}/>}
    </div>
    <Pagination total={userPager.total} page={userPager.page} onChange={userPager.setPage} size={userPager.size}/>
    {creating&&<CreateUserModal onClose={()=>setCreating(false)} onCreated={()=>{setCreating(false);setQuery('');load()}}/>}
    {leaving&&<DisableModal user={leaving.user} users={users} start={leaving.has} onChanged={load} onClose={()=>setLeaving(null)}/>}
    {editingEmail&&<UserEmailModal user={editingEmail} onClose={()=>setEditingEmail(null)} onSaved={()=>{setEditingEmail(null);load()}}/>}
    {editingQuota&&limits&&<UserQuotaModal user={editingQuota} defaults={limits} onClose={()=>setEditingQuota(null)} onSaved={()=>{setEditingQuota(null);load()}}/>}
    {pendingReset&&<ConfirmModal title={t('Reset quota')} target={pendingReset.username} text={t("Reset today's counters for this user?")} confirmLabel={t('Reset')} busy={resetting} error={resetError} onCancel={()=>setPendingReset(null)} onConfirm={confirmReset}/>}
  </>
}

// UserEmailModal: the administrator vouches for the address, so any provider is
// accepted; blank removes it.
function UserEmailModal({user,onClose,onSaved}:{user:User;onClose:()=>void;onSaved:()=>void}){
  const {t}=useI18n()
  const [email,setEmail]=useState(user.email||'')
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy)return
    setBusy(true);setError('')
    try{await api<User>(`/api/v1/admin/users/${user.id}`,{method:'PATCH',...jsonBody({email:email.trim()})});onSaved()}
    catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('Change email')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('Change email')}</h3>
    <p className="modal-target">{user.username}</p>
    <p className="modal-text">{t('Takes effect right away. Make sure the address belongs to this user. Leave blank to remove it.')}</p>
    <div className="modal-form">
      <Input crossOrigin="" width="100%" autoFocus autoComplete="off" value={email} onChange={e=>{setEmail(e.target.value);setError('')}}>{t('Email')}</Input>
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={email.trim()===(user.email||'')}>{t('Save')}</Button></div>
  </form></div>
}

// UserQuotaModal: per-user quota and RPM overrides (PATCH /api/v1/admin/users/{id}).
// Empty or 0 clears an override back to the global default shown in each placeholder.
function UserQuotaModal({user,defaults,onClose,onSaved}:{user:User;defaults:QuotaSettings;onClose:()=>void;onSaved:()=>void}){
  const {t}=useI18n()
  const initial=(n?:number)=>n&&n>0?String(n):''
  const [form,setForm]=useState<Record<QuotaOverrideKey,string>>({
    quota_storage_mb: initial(user.quota_storage_mb),
    quota_daily_retrieval: initial(user.quota_daily_retrieval),
    quota_daily_enhance: initial(user.quota_daily_enhance),
    quota_daily_upload: initial(user.quota_daily_upload),
    rpm_retrieval: initial(user.rpm_retrieval),
    rpm_upload: initial(user.rpm_upload),
    rpm_enhance: initial(user.rpm_enhance),
  })
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const setField=(k:QuotaOverrideKey,v:string)=>{setForm(cur=>({...cur,[k]:v}));setError('')}
  const clearAll=()=>{
    setForm({quota_storage_mb:'',quota_daily_retrieval:'',quota_daily_enhance:'',quota_daily_upload:'',rpm_retrieval:'',rpm_upload:'',rpm_enhance:''})
    setError('')
  }
  const anyFilled=QUOTA_OVERRIDE_KEYS.some(k=>form[k].trim()!=='')
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy)return
    const payload:Record<QuotaOverrideKey,number>={
      quota_storage_mb:0,quota_daily_retrieval:0,quota_daily_enhance:0,quota_daily_upload:0,rpm_retrieval:0,rpm_upload:0,rpm_enhance:0,
    }
    for(const k of QUOTA_OVERRIDE_KEYS){
      const raw=form[k].trim()
      if(raw===''){payload[k]=0;continue}
      if(!/^\d+$/.test(raw)){setError(t('Quota values must be whole numbers (0 or blank for default).'));return}
      const n=Number(raw)
      if(!Number.isSafeInteger(n)||n<0){setError(t('Quota values must be whole numbers (0 or blank for default).'));return}
      payload[k]=n
    }
    setBusy(true);setError('')
    try{
      await api<User>(`/api/v1/admin/users/${user.id}`,{method:'PATCH',...jsonBody(payload)})
      onSaved()
    }catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  const ph=(n:number)=>`${t('Default')} ${n}`
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card quota-modal-card" role="dialog" aria-modal="true" aria-label={t('User quota')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('User quota')}</h3>
    <p className="modal-target">{user.username}</p>
    <p className="modal-text">{t('Leave blank or enter 0 to inherit the global default. Changes take effect immediately.')}</p>
    <div className="modal-form">
      <p className="quota-modal-section">{t('Quota limits')}</p>
      <div className="modal-two-col">
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.storage_limit_mb)} value={form.quota_storage_mb} onChange={e=>setField('quota_storage_mb',e.target.value)}>{t('Storage limit (MB)')}</Input>
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.daily_upload)} value={form.quota_daily_upload} onChange={e=>setField('quota_daily_upload',e.target.value)}>{t('Daily upload')}</Input>
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.daily_retrieval)} value={form.quota_daily_retrieval} onChange={e=>setField('quota_daily_retrieval',e.target.value)}>{t('Daily retrieval')}</Input>
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.daily_enhance)} value={form.quota_daily_enhance} onChange={e=>setField('quota_daily_enhance',e.target.value)}>{t('Daily enhance')}</Input>
      </div>
      <p className="quota-modal-section">{t('Rate limits (per minute)')}</p>
      <div className="modal-two-col">
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.rpm_retrieval)} value={form.rpm_retrieval} onChange={e=>setField('rpm_retrieval',e.target.value)}>{t('Retrieval RPM')}</Input>
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.rpm_upload)} value={form.rpm_upload} onChange={e=>setField('rpm_upload',e.target.value)}>{t('Upload RPM')}</Input>
        <Input crossOrigin="" width="100%" htmlType="number" min={0} placeholder={ph(defaults.rpm_enhance)} value={form.rpm_enhance} onChange={e=>setField('rpm_enhance',e.target.value)}>{t('Enhance RPM')}</Input>
      </div>
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions quota-modal-actions">
      <Button auto scale={.8} ghost onClick={clearAll} disabled={busy||!anyFilled}>{t('Use defaults')}</Button>
      <div className="quota-modal-actions-right">
        <Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button>
        <Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Save')}</Button>
      </div>
    </div>
  </form></div>
}

// CreateUserModal: an administrator opens an account directly. Username and
// password follow the sign-up rules (checked server-side); email is optional.
// Same .modal-* shell as ConfirmModal: Escape/backdrop close unless busy.
function CreateUserModal({onClose,onCreated}:{onClose:()=>void;onCreated:()=>void}){
  const {t}=useI18n()
  const [username,setUsername]=useState('')
  const [email,setEmail]=useState('')
  const [password,setPassword]=useState('')
  const [role,setRole]=useState<Role>('user')
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy)return
    setBusy(true);setError('')
    try{await api<User>('/api/v1/admin/users',{method:'POST',...jsonBody({username:username.trim(),email:email.trim(),password,role})});onCreated()}
    catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('New user')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('New user')}</h3>
    <p className="modal-text">{t('The account can sign in right away with this username and password.')}</p>
    <div className="modal-form">
      <Input crossOrigin="" width="100%" autoFocus autoComplete="off" value={username} onChange={e=>setUsername(e.target.value)}>{t('Username')}</Input>
      <Input crossOrigin="" width="100%" autoComplete="off" placeholder={t('Optional')} value={email} onChange={e=>setEmail(e.target.value)}>{t('Email')}</Input>
      <div>
        <Input.Password crossOrigin="" width="100%" autoComplete="new-password" value={password} onChange={e=>setPassword(e.target.value)}>{t('Password')}</Input.Password>
        <p className="modal-hint">{t('At least 10 characters.')}</p>
      </div>
      <div className="modal-field">
        <span>{t('Role')}</span>
        <Select width="100%" value={role} onChange={v=>setRole(v as Role)} aria-label={t('Role')}>
          <Select.Option value="user">{t('user')}</Select.Option>
          <Select.Option value="admin">{t('admin')}</Select.Option>
        </Select>
      </div>
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={!username.trim()||!password}>{t('Create')}</Button></div>
  </form></div>
}
