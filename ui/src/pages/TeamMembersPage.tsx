import { useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { RefreshCw, Search, Trash2, UserCheck, UserPlus } from '../icons'
import { api, jsonBody } from '../api'
import { isManager, type AuthState } from '../nav'
import type { Team, TeamInvite, TeamMember, TeamRole, User } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { useCheck } from '../hooks/useCheck'
import { needChoice } from '../lib/checks'
import { Avatar } from '../components/Avatar'
import { ConfirmModal } from '../components/ConfirmModal'
import { Empty } from '../components/Empty'
import { Choice, FormModal } from '../components/FormModal'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { Pagination } from '../components/Pagination'
import { Panel } from '../components/Panel'
import { RowMenu, type RowAction } from '../components/RowMenu'
import { SettingRow } from '../components/SettingRow'
import { InviteModal, TEAM_ROLES, UserSelect, teamApi } from '../components/TeamModals'
import { useFitRows } from '../hooks/useFitRows'
import { usePaged } from '../hooks/usePaged'
import { useResource, waiting } from '../hooks/useResource'
import { formatRecent } from '../lib/format'

// TeamMembersPage lists a team's members and, for those who manage it, the
// open invitations. With users it is part of the platform's team list: an
// administrator adds people directly, without being in the team.
export function TeamMembersPage({team,auth,users,onTeams}:{team:Team;auth:AuthState;users?:User[];onTeams:()=>Promise<void>}){
  const {t,language}=useI18n()
  const lead=team.role==='owner'||auth.user.role==='admin',manage=lead||isManager(team)
  const list=useResource(()=>api<{members:TeamMember[]}>(teamApi(team.id,'/members')).then(v=>v.members),[team.id])
  const invites=useResource(()=>manage&&!users?api<{invites:TeamInvite[]}>(teamApi(team.id,'/invites')).then(v=>v.invites):Promise.resolve([]),[team.id,manage])
  const members=list.data||[]
  const [query,setQuery]=useState('')
  const q=query.trim().toLowerCase()
  const visible=q?members.filter(m=>m.username.toLowerCase().includes(q)||m.email.toLowerCase().includes(q)):members
  const body=useRef<HTMLTableSectionElement>(null)
  const fit=useFitRows(body,`${visible.length} ${invites.data?.length}`,10,20)
  const pager=usePaged(visible,users?10:fit)
  const [adding,setAdding]=useState(false)
  const [pending,setPending]=useState<{kind:'remove'|'transfer';member:TeamMember}|{kind:'withdraw';invite:TeamInvite}|null>(null)
  const [busy,setBusy]=useState(false)
  const run=async(change:()=>Promise<unknown>)=>{
    if(busy)return
    setBusy(true)
    try{await change();setPending(null);list.reload();invites.reload();void onTeams()}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  const member=(m:TeamMember)=>teamApi(team.id,`/members/${encodeURIComponent(m.user_id)}`)
  const setRole=(m:TeamMember,role:TeamRole)=>run(()=>api(member(m),{method:'PATCH',...jsonBody({role})}))
  const ask=(next:NonNullable<typeof pending>)=>{setPending(next)}
  // Nobody changes their own role or the owner's; administrators are up to the
  // owner. Leaving is in the team's settings.
  const actions=(m:TeamMember):RowAction[]=>m.role==='owner'||m.user_id===auth.user.id&&!users||!(m.role==='admin'?lead:manage)?[]:[
    ...lead?[
      {label:t(m.role==='admin'?'Make a member':'Make team administrator'),icon:<UserCheck/>,disabled:busy,onAction:()=>void setRole(m,m.role==='admin'?'member':'admin')},
      {label:t('Hand over the team'),icon:<RefreshCw/>,disabled:m.disabled,onAction:()=>ask({kind:'transfer',member:m})},
    ]:[],
    {label:t('Remove from the team'),icon:<Trash2/>,danger:true,onAction:()=>ask({kind:'remove',member:m})},
  ]
  if(waiting(list,invites))return <Loading/>
  if(!list.data)return <LoadError error={list.error} onRetry={list.reload}/>
  const add=manage&&<Button auto scale={.7} type="secondary" icon={<UserPlus/>} onClick={()=>setAdding(true)}>{t(users?'Add member':'Invite member')}</Button>
  return <>
    {users?<div className="drawer-tools"><span>{t('{n} members',{n:members.length})}</span>{add}</div>
    :<PageHeader title={t('Members')} actions={<>
      <label className="table-search compact"><Search size={13}/><input value={query} onChange={e=>setQuery(e.target.value)} placeholder={t('Name or email')} aria-label={t('Name or email')}/></label>{add}</>}/>}
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Members')}>
      <table className="data-table fixed-table card-table users-table member-table">
        <thead><tr><th>{t('Member')}</th><th>{t('Role')}</th><th>{t('Last used')}</th><th/></tr></thead>
        <tbody ref={body}>{pager.paged.map(m=>{const items=actions(m);return <tr key={m.user_id}>
          <td className="c-main"><div className="user-cell"><Avatar user={m}/><div><div className="cell-line"><strong title={m.username}>{m.username}</strong>{m.disabled&&<small>{t('Account disabled')}</small>}</div><small title={m.email}>{m.email||t('No email')}</small></div></div></td>
          <td className="c-side">{t(TEAM_ROLES[m.role])}</td>
          <td className="c-meta">{formatRecent(m.last_active_at,language)}</td>
          <td className="c-act">{items.length>0&&<div className="row-actions"><RowMenu items={items} label={t('Manage')}/></div>}</td>
        </tr>})}</tbody>
      </table>
      {!visible.length&&<Empty icon={Search} title={t('No matching members.')} text={t('Try a different keyword.')}/>}
    </div>
    <Pagination total={pager.total} page={pager.page} onChange={pager.setPage} size={pager.size}/>
    {invites.error&&<LoadError error={invites.error} onRetry={invites.reload}/>}
    {!!invites.data?.length&&<Panel title={t('Pending invitations')} flush>
      {invites.data.map(v=><SettingRow key={v.id} inline label={v.email||t('Anyone with the link')} hint={t('{role}, valid until {time}',{role:t(TEAM_ROLES[v.role]),time:formatRecent(v.expires_at,language)})}>
        <Button auto scale={.7} disabled={busy} onClick={()=>ask({kind:'withdraw',invite:v})}>{t('Withdraw')}</Button></SettingRow>)}
    </Panel>}
    {adding&&(users?<AddMemberModal team={team} users={users.filter(u=>!u.disabled&&!members.some(m=>m.user_id===u.id))} onClose={()=>setAdding(false)} onAdded={()=>{setAdding(false);list.reload();void onTeams()}}/>
      :<InviteModal team={team} lead={lead} onClose={()=>setAdding(false)} onCreated={invites.reload}/>)}
    {pending?.kind==='remove'&&<ConfirmModal title={t('Remove from the team')} target={pending.member.username} text={t('They lose access to the team’s projects right away. Projects and tokens they created for the team stay.')}
      confirmLabel={t('Remove')} danger busy={busy} onCancel={()=>setPending(null)} onConfirm={()=>void run(()=>api(member(pending.member),{method:'DELETE'}))}/>}
    {pending?.kind==='transfer'&&<ConfirmModal title={t('Hand over the team')} target={pending.member.username} text={t('They become the owner, and the previous owner becomes a team administrator.')}
      confirmLabel={t('Hand over')} busy={busy} onCancel={()=>setPending(null)} onConfirm={()=>void run(()=>api(teamApi(team.id,'/transfer'),{method:'POST',...jsonBody({user_id:pending.member.user_id})}))}/>}
    {pending?.kind==='withdraw'&&<ConfirmModal title={t('Withdraw the invitation')} target={pending.invite.email||undefined} text={t('Its link stops working right away.')}
      confirmLabel={t('Withdraw')} danger busy={busy} onCancel={()=>setPending(null)} onConfirm={()=>void run(()=>api(teamApi(team.id,`/invites/${encodeURIComponent(pending.invite.id)}`),{method:'DELETE'}))}/>}
  </>
}

function AddMemberModal({team,users,onClose,onAdded}:{team:Team;users:User[];onClose:()=>void;onAdded:()=>void}){
  const {t}=useI18n()
  const [user,setUser]=useState('')
  const [role,setRole]=useState<TeamRole>('member')
  const check=useCheck({user:needChoice(t,t('User'),user)})
  return <FormModal title={t('Add member')} target={team.name} submitLabel={t('Add')} check={check} onClose={onClose}
    onSubmit={async()=>{await api(teamApi(team.id,'/members'),{method:'POST',...jsonBody({user_id:user,role})});onAdded()}}>
    <UserSelect label={t('User')} error={check.of('user')} users={users} value={user} onChange={setUser}/>
    <Choice label={t('Role')} value={role} onChange={setRole} options={[['member',t(TEAM_ROLES.member)],['admin',t(TEAM_ROLES.admin)]]}/>
  </FormModal>
}
