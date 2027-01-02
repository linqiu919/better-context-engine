import { useEffect, useRef, useState } from 'react'
import { Input, Loading } from '@geist-ui/core'
import { Select } from '../components/Select'
import { Button } from '../components/Button'
import { Key, LogOut, Mail, Slash, Play, Search, Sliders, UserPlus } from '../icons'
import { api, jsonBody } from '../api'
import type { Handover, QuotaSettings, Role, User } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { LIMIT_MAX, emailAddress, newPassword, userName, whole } from '../lib/checks'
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
import { bytes, formatRecent } from '../lib/format'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { useEscape } from '../hooks/useEscape'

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
// The fields of the quota dialog: the limit, its label, the default and the highest value.
const QUOTA_FIELDS:readonly (readonly [QuotaOverrideKey,string,keyof QuotaSettings,number])[]=[
  ['quota_storage_mb','Storage limit (MB)','storage_limit_mb',LIMIT_MAX.storage],['quota_daily_upload','Daily upload','daily_upload',LIMIT_MAX.daily],
  ['quota_daily_retrieval','Daily retrieval','daily_retrieval',LIMIT_MAX.daily],['quota_daily_enhance','Daily enhance','daily_enhance',LIMIT_MAX.daily],
  ['rpm_retrieval','Retrieval RPM','rpm_retrieval',LIMIT_MAX.rpm],['rpm_upload','Upload RPM','rpm_upload',LIMIT_MAX.rpm],['rpm_enhance','Enhance RPM','rpm_enhance',LIMIT_MAX.rpm],
]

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
  const [leaving,setLeaving]=useState<{user:User;has:Handover}|null>(null)
  const act=async(user:User,run:()=>Promise<void>)=>{
    if(toggling)return
    setToggling(user.id)
    try{await run()}
    catch(e){toast.error(`${user.username}: ${t((e as Error).message)}`)}
    finally{setToggling(null)}
  }
  const enable=(user:User)=>act(user,async()=>{await api(`/api/v1/admin/users/${user.id}`,{method:'PATCH',...jsonBody({disabled:false})});load()})
  const handOver=(user:User)=>act(user,async()=>setLeaving({user,has:await api<Handover>(handoverPath(user.id))}))
  const [editingEmail,setEditingEmail]=useState<User|null>(null)
  const [editingQuota,setEditingQuota]=useState<User|null>(null)
  const [pendingReset,setPendingReset]=useState<User|null>(null)
  const [resetting,setResetting]=useState(false)
  const confirmReset=async()=>{
    if(!pendingReset||resetting)return
    setResetting(true)
    try{await api(`/api/v1/admin/users/${pendingReset.id}/reset-quota`,{method:'POST'});setPendingReset(null);load();toast.ok('Quota reset')}
    catch(e){toast.error(e)}
    finally{setResetting(false)}
  }
  const [creating,setCreating]=useState(false)
  if(!users)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  return <>
    <PageHeader title={t('User management')} description={t('Local accounts, repository ownership and retrieval usage.')}
      actions={<>
        <label className="table-search compact"><Search size={13}/><input type="search" placeholder={t('Filter by username')} aria-label={t('Filter by username')} value={query} onChange={e=>setQuery(e.target.value)}/></label>
        <Button auto scale={0.75} type="secondary" icon={<UserPlus/>} onClick={()=>setCreating(true)}>{t('New user')}</Button>
      </>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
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
            <td className="mid-only">{formatRecent(user.last_active_at,language)}</td>
            <td className="c-act"><RowActions max={2} items={[
              {label:t('Email'),icon:<Mail/>,onAction:()=>setEditingEmail(user)},
              ...(user.role==='admin'?[]:[
                ...(limits?[{label:t('Quota'),icon:<Sliders/>,onAction:()=>setEditingQuota(user)}]:[]),
                {label:t('Reset'),icon:<Key/>,onAction:()=>{setPendingReset(user)}},
                {label:t(user.disabled?'Enable':'Disable'),icon:user.disabled?<Play/>:<Slash/>,disabled:!!toggling,onAction:()=>void(user.disabled?enable(user):handOver(user))},
                ...(user.disabled?[{label:t('Handover'),icon:<LogOut/>,disabled:!!toggling,onAction:()=>void handOver(user)}]:[]),
              ]),
            ]}/></td>
          </tr>
        })}</tbody>
      </table>
      {visible.length===0&&<Empty icon={Search} title={t('No matching users.')} text={t('Try a different keyword.')}/>}
    </div>
    <Pagination total={userPager.total} page={userPager.page} onChange={userPager.setPage} size={userPager.size}/>
    {creating&&<CreateUserModal onClose={()=>setCreating(false)} onCreated={()=>{setCreating(false);setQuery('');load();toast.ok('User created')}}/>}
    {leaving&&<DisableModal user={leaving.user} users={users} start={leaving.has} onChanged={load} onClose={()=>setLeaving(null)}/>}
    {editingEmail&&<UserEmailModal user={editingEmail} onClose={()=>setEditingEmail(null)} onSaved={()=>{setEditingEmail(null);load();toast.ok('Saved')}}/>}
    {editingQuota&&limits&&<UserQuotaModal user={editingQuota} defaults={limits} onClose={()=>setEditingQuota(null)} onSaved={()=>{setEditingQuota(null);load();toast.ok('Saved')}}/>}
    {pendingReset&&<ConfirmModal title={t('Reset quota')} target={pendingReset.username} text={t("Reset today's counters for this user?")} confirmLabel={t('Reset')} busy={resetting} onCancel={()=>setPendingReset(null)} onConfirm={confirmReset}/>}
  </>
}

// UserEmailModal: the administrator vouches for the address, so any provider is
// accepted; blank removes it.
function UserEmailModal({user,onClose,onSaved}:{user:User;onClose:()=>void;onSaved:()=>void}){
  const {t}=useI18n()
  const [email,setEmail]=useState(user.email||'')
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const check=useCheck({email:emailAddress(t,email)})
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{await api<User>(`/api/v1/admin/users/${user.id}`,{method:'PATCH',...jsonBody({email:email.trim()})});onSaved()}
    catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('Change email')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('Change email')}</h3>
    <p className="modal-target">{user.username}</p>
    <p className="modal-text">{t('Takes effect right away. Make sure the address belongs to this user. Leave blank to remove it.')}</p>
    <div className="modal-form">
      <TextField autoFocus optional label={t('Email')} value={email} onChange={v=>{setEmail(v);setError('')}} error={check.of('email')}/>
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
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const setField=(k:QuotaOverrideKey,v:string)=>{setForm(cur=>({...cur,[k]:v}));setError('')}
  const clearAll=()=>{
    setForm({quota_storage_mb:'',quota_daily_retrieval:'',quota_daily_enhance:'',quota_daily_upload:'',rpm_retrieval:'',rpm_upload:'',rpm_enhance:''})
    setError('')
  }
  const anyFilled=QUOTA_OVERRIDE_KEYS.some(k=>form[k].trim()!=='')
  // Blank and 0 both stand for the default of the site.
  const check=useCheck(Object.fromEntries(QUOTA_FIELDS.map(([key,label,,max])=>[key,whole(t,t(label),form[key],0,max,true)])))
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    const payload=Object.fromEntries(QUOTA_FIELDS.map(([key])=>[key,Number(form[key])]))
    setBusy(true);setError('')
    try{
      await api<User>(`/api/v1/admin/users/${user.id}`,{method:'PATCH',...jsonBody(payload)})
      onSaved()
    }catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  const fields=(from:number,to:number)=>QUOTA_FIELDS.slice(from,to).map(([key,label,limit])=><TextField key={key} number label={t(label)} min={0} placeholder={`${t('Default')} ${defaults[limit]}`} value={form[key]} onChange={v=>setField(key,v)} error={check.of(key)}/>)
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card quota-modal-card" role="dialog" aria-modal="true" aria-label={t('User quota')} onClick={e=>e.stopPropagation()} noValidate onSubmit={submit}>
    <h3>{t('User quota')}</h3>
    <p className="modal-target">{user.username}</p>
    <p className="modal-text">{t('Leave blank or enter 0 to inherit the global default. Changes take effect immediately.')}</p>
    <div className="modal-form">
      <p className="quota-modal-section">{t('Quota limits')}</p>
      <div className="modal-two-col">{fields(0,4)}</div>
      <p className="quota-modal-section">{t('Rate limits (per minute)')}</p>
      <div className="modal-two-col three">{fields(4,7)}</div>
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
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const check=useCheck({username:userName(t,username),email:emailAddress(t,email),password:newPassword(t,t('Password'),password)})
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{await api<User>('/api/v1/admin/users',{method:'POST',...jsonBody({username:username.trim(),email:email.trim(),password,role})});onCreated()}
    catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('New user')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('New user')}</h3>
    <p className="modal-text">{t('The account can sign in right away with this username and password.')}</p>
    <div className="modal-form">
      <TextField autoFocus label={t('Username')} value={username} onChange={setUsername} error={check.of('username')}/>
      <TextField optional label={t('Email')} value={email} onChange={setEmail} error={check.of('email')}/>
      <TextField secret label={t('Password')} placeholder={t('At least 10 characters.')} value={password} onChange={setPassword} error={check.of('password')}/>
      <div className="modal-field">
        <span>{t('Role')}</span>
        <Select<Role> field label={t('Role')} value={role} options={[['user',t('user')],['admin',t('admin')]]} onChange={setRole}/>
      </div>
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Create')}</Button></div>
  </form></div>
}
