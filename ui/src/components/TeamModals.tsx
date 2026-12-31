import { useEffect, useState } from 'react'
import { Button, Input, Select } from '@geist-ui/core'
import { Check, Copy } from '../icons'
import { api, jsonBody } from '../api'
import type { InvitePreview, Team, TeamInvite, TeamRole, User } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { siteBaseUrl } from '../site/mcpConfig'
import { ConfirmModal } from './ConfirmModal'
import { Choice, FormModal } from './FormModal'

export const TEAM_NAME_MAX=40
export const teamApi=(id:string,rest='')=>`/api/v1/teams/${encodeURIComponent(id)}${rest}`
// Labels of the roles in a team; "admin" alone names the one of the platform.
export const TEAM_ROLES:Record<TeamRole,string>={owner:'Owner',admin:'Team administrator',member:'Member'}

export function UserSelect({users,value,onChange,label}:{users:User[];value:string;onChange:(id:string)=>void;label:string}){
  return <div className="modal-field"><span>{label}</span>
    <Select width="100%" value={value} onChange={v=>onChange(String(v))} aria-label={label}>{users.map(u=><Select.Option key={u.id} value={u.id}>{u.username}</Select.Option>)}</Select>
  </div>
}

// CreateTeamModal: with users, an administrator picks the owner.
export function CreateTeamModal({users,me,onClose,onCreated}:{users?:User[];me:string;onClose:()=>void;onCreated:(team:Team)=>void}){
  const {t}=useI18n()
  const [name,setName]=useState('')
  const [owner,setOwner]=useState(me)
  return <FormModal title={t('New team')} text={t('Members of a team share its cloud projects and repositories.')} submitLabel={t('Create')} disabled={!name.trim()} onClose={onClose}
    onSubmit={async()=>onCreated(await api<Team>('/api/v1/teams',{method:'POST',...jsonBody({name,owner_id:owner})}))}>
    <Input crossOrigin="" width="100%" autoFocus autoComplete="off" maxLength={TEAM_NAME_MAX} value={name} onChange={e=>setName(e.target.value)}>{t('Team name')}</Input>
    {users&&<UserSelect label={t('Owner')} users={users} value={owner} onChange={setOwner}/>}
  </FormModal>
}

// InviteModal creates an invitation and then shows its link, which only this
// answer contains. lead may also invite administrators.
export function InviteModal({team,lead,onClose,onCreated}:{team:Team;lead:boolean;onClose:()=>void;onCreated:()=>void}){
  const {t}=useI18n()
  const [email,setEmail]=useState('')
  const [role,setRole]=useState<TeamRole>('member')
  const [created,setCreated]=useState<{invite:TeamInvite;token:string;mailed:boolean}|null>(null)
  const [copied,copy]=useCopy()
  if(created){
    const link=`${siteBaseUrl()}/#invite=${created.token}`
    return <div className="modal-backdrop"><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Invitation link')}>
      <h3>{t('Invitation link')}</h3>
      <p className="modal-text">{created.mailed?t('The invitation was mailed to {email}. You can also send the link yourself.',{email:created.invite.email}):t('Send this link to the person you invite. It is shown only once.')}</p>
      <div className="token-row token-reveal">
        <code className="inline-code">{link}</code>
        <button type="button" className="icon-button" onClick={()=>void copy(link)} aria-label={t('Copy link')} title={t(copied?'Copied':'Copy link')}>{copied?<Check size={14}/>:<Copy size={14}/>}</button>
      </div>
      <p className="modal-hint">{t('Valid for 7 days, for one person.')}</p>
      <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Done')}</Button></div>
    </div></div>
  }
  return <FormModal title={t('Invite member')} target={team.name} submitLabel={t('Create invitation')} onClose={onClose}
    onSubmit={async()=>{setCreated(await api(teamApi(team.id,'/invites'),{method:'POST',...jsonBody({email:email.trim(),role})}));onCreated()}}>
    <div>
      <Input crossOrigin="" width="100%" autoFocus autoComplete="off" placeholder={t('Optional')} value={email} onChange={e=>setEmail(e.target.value)}>{t('Email')}</Input>
      <p className="modal-hint">{t('With an address, only the account with this email can join. Without one, whoever opens the link first can.')}</p>
    </div>
    {lead&&<Choice label={t('Role')} value={role} onChange={setRole} options={[['member',t(TEAM_ROLES.member)],['admin',t(TEAM_ROLES.admin)]]}/>}
  </FormModal>
}

// JoinTeam answers an opened invitation link. Someone already in the team is
// taken there without a question.
export function JoinTeam({token,onClose,onJoined}:{token:string;onClose:()=>void;onJoined:(team:string)=>void}){
  const {t}=useI18n()
  const [invite,setInvite]=useState<InvitePreview|null>(null)
  const [error,setError]=useState('')
  const [busy,setBusy]=useState(false)
  useEffect(()=>{
    let alive=true
    api<InvitePreview>('/api/v1/invites/preview',{method:'POST',...jsonBody({token})}).then(v=>{if(!alive)return;if(v.joined)onJoined(v.team_id);else setInvite(v)},e=>{if(alive)setError(t((e as Error).message))})
    return()=>{alive=false}
  // eslint-disable-next-line react-hooks/exhaustive-deps
  },[token])
  const accept=async()=>{
    setBusy(true);setError('')
    try{onJoined((await api<{team_id:string}>('/api/v1/invites/accept',{method:'POST',...jsonBody({token})})).team_id)}
    catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  if(!invite)return error?<div className="modal-backdrop" onClick={onClose}><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Cannot join the team')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Cannot join the team')}</h3>
    <p className="modal-text">{error}</p>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Close')}</Button></div>
  </div></div>:null
  return <ConfirmModal title={t('Join team “{team}”?',{team:invite.team})}
    text={t('{name} invites you as {role}. The team has {n} members, who share its cloud projects and repositories. Your own projects stay private.',{name:invite.inviter||t('The team'),role:t(TEAM_ROLES[invite.role]),n:invite.members})}
    confirmLabel={t('Join')} busy={busy} error={error} onCancel={onClose} onConfirm={()=>void accept()}/>
}
