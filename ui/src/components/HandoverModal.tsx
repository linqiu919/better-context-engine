import { useState } from 'react'
import { Button } from './Button'
import { api, jsonBody } from '../api'
import type { Handover, User } from '../types'
import { useI18n } from '../i18n'
import { FormModal } from './FormModal'
import { TEAM_ROLES } from './TeamModals'
import { Select, type Option } from './Select'

export const handoverPath=(id:string)=>`/api/v1/admin/users/${encodeURIComponent(id)}/handover`

// DisableModal disables an account and hands over what others still need from
// it: teams it owns, its cloud projects and the tokens it made for teams. For
// an account that is disabled already it only does the latter. onChanged tells
// that something was done, onClose also closes the dialog.
export function DisableModal({user,users,start,onChanged,onClose}:{user:User;users:User[];start:Handover;onChanged:()=>void;onClose:()=>void}){
  const {t}=useI18n()
  const [has,setHas]=useState(start)
  const [disabled,setDisabled]=useState(user.disabled)
  const owned=has.teams.filter(v=>v.role==='owner')
  const [owners,setOwners]=useState<Record<string,string>>(()=>Object.fromEntries(owned.map(v=>[v.id,v.members.find(m=>m.role==='admin')?.user_id||''])))
  const [projectsTeam,setProjectsTeam]=useState(start.teams.length===1?start.teams[0].id:'')
  const [revoke,setRevoke]=useState(false)
  const [leave,setLeave]=useState(true)
  // Projects can only go to a team, so without one there is nothing to choose.
  const teams:Option[]=[...has.teams.map((v):Option=>[v.id,v.name,false,t('Their teams')]),...has.other_teams.map((v):Option=>[v.id,v.name,false,t('Other teams')])]
  const movable=has.projects.length>0&&teams.length>0
  // Tokens stay behind in teams the person has left, too.
  const inTeams=has.teams.length>0,something=inTeams||has.tokens.length>0||movable
  const others=users.filter(u=>!u.disabled&&u.id!==user.id)
  const submit=async()=>{
    if(!disabled){
      await api(`/api/v1/admin/users/${encodeURIComponent(user.id)}`,{method:'PATCH',...jsonBody({disabled:true})})
      setDisabled(true);onChanged()
    }
    if(something){
      const next=await api<Handover>(handoverPath(user.id),{method:'POST',...jsonBody({owners:Object.fromEntries(Object.entries(owners).filter(([,id])=>id)),projects_team:projectsTeam,revoke_tokens:revoke,leave})})
      onChanged()
      if(next.failed?.length){
        setHas(next)
        throw new Error(next.failed.map(f=>`${f.name}: ${t(f.error)}`).join('; '))
      }
    }
    onClose()
  }
  if(disabled&&!something)return <div className="modal-backdrop" onClick={onClose}><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Handover')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Handover')}</h3><p className="modal-target">{user.username}</p>
    <p className="modal-text">{t(has.projects.length?'Its cloud projects can only go to a team, and there is none yet. Create one first.':'This account has nothing that others still need.')}</p>
    <div className="modal-actions"><Button auto scale={.8} onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
  return <FormModal title={t(disabled?'Handover':'Disable account')} target={user.username} wide={something}
    text={t(disabled?'What others still need from this account.':'The account can no longer log in and its tokens stop working. You can enable it again at any time.')}
    submitLabel={t(disabled?'Handover':something?'Disable and hand over':'Disable')} onClose={onClose} onSubmit={submit}>
    {something&&<>
      {owned.map(v=><div key={v.id} className="modal-field"><span>{t('New owner of {team}',{team:v.name})}</span>
        <Select field label={t('New owner of {team}',{team:v.name})} value={owners[v.id]||''} onChange={id=>setOwners(cur=>({...cur,[v.id]:id}))} options={[['',t('Decide later')],
          ...v.members.map((m):Option=>[m.user_id,`${m.username} · ${t(TEAM_ROLES[m.role])}`,false,t('In the team')]),
          ...others.filter(u=>!v.members.some(m=>m.user_id===u.id)).map((u):Option=>[u.id,u.username,false,t('Everyone else')])]}/></div>)}
      {movable&&<div className="modal-field"><span>{t('{n} cloud projects of their own go to',{n:has.projects.length})}</span>
        <Select field label={t('{n} cloud projects of their own go to',{n:has.projects.length})} value={projectsTeam} options={[['',t('Stay with the account; syncing stops')],...teams]} onChange={setProjectsTeam}/><p className="modal-hint">{has.projects.slice(0,5).map(p=>p.name).join(', ')}{has.projects.length>5&&' …'}</p></div>}
      {has.tokens.length>0&&<label className="modal-check"><input type="checkbox" checked={revoke} onChange={e=>setRevoke(e.target.checked)}/>
        <span>{t('Revoke the {n} team tokens this person made',{n:has.tokens.length})}<small>{t('They keep working otherwise: {names}. Automatic publishing may be using them.',{names:has.tokens.map(v=>v.name).join(', ')})}</small></span></label>}
      {inTeams&&<label className="modal-check"><input type="checkbox" checked={leave} onChange={e=>setLeave(e.target.checked)}/>
        <span>{t('Take them out of their teams')}<small>{has.teams.map(v=>v.name).join(', ')}</small></span></label>}
    </>}
  </FormModal>
}
