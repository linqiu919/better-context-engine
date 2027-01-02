import { useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { AuthState } from '../nav'
import type { Team, TeamDetail } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { useCheck } from '../hooks/useCheck'
import { need } from '../lib/checks'
import { ConfirmModal } from '../components/ConfirmModal'
import { LoadError } from '../components/LoadError'
import { Panel } from '../components/Panel'
import { QuotaBar } from '../components/QuotaBar'
import { SettingRow, Toggle } from '../components/SettingRow'
import { TEAM_NAME_MAX, TEAM_ROLES, teamApi } from '../components/TeamModals'
import { useResource } from '../hooks/useResource'
import { bytes } from '../lib/format'

export const DISSOLVE_TEXT='Members, invitations, repositories and the team’s tokens are removed for good. Cloud projects have to be deleted or moved out first.'

// TeamSettingsPage: the team itself, and leaving or dissolving it.
export function TeamSettingsPage({team,auth,onTeams,onNavigate}:{team:Team;auth:AuthState;onTeams:()=>Promise<void>;onNavigate:(path:string)=>void}){
  const {t}=useI18n()
  const lead=team.role==='owner'||auth.user.role==='admin'
  const detail=useResource(()=>api<TeamDetail>(teamApi(team.id)),[team.id])
  const [name,setName]=useState(team.name)
  const [pending,setPending]=useState<'leave'|'dissolve'|null>(null)
  const [busy,setBusy]=useState(false)
  const run=async(change:()=>Promise<unknown>,after?:()=>void)=>{
    if(busy)return
    setBusy(true)
    try{await change();await onTeams();after?.()}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  const check=useCheck({name:need(t,t('Team name'),name)})
  const rename=(e:React.FormEvent)=>{e.preventDefault();if(check.ok()&&name.trim()!==team.name)void run(()=>api(teamApi(team.id),{method:'PATCH',...jsonBody({name})}),()=>toast.ok('Saved'))}
  const ask=(next:typeof pending)=>{setPending(next)}
  if(!detail.data)return detail.error?<LoadError error={detail.error} onRetry={detail.reload}/>:<Loading/>
  return <>
    <Panel title={t('Team')} flush>
      <SettingRow label={t('Team name')} error={check.of('name')}>{lead?<form className="name-field" onSubmit={rename}>
        <input className="setting-input plain" aria-label={t('Team name')} aria-invalid={!!check.of('name')||undefined} maxLength={TEAM_NAME_MAX} value={name} onChange={e=>setName(e.target.value)}/>
        <Button auto scale={.7} htmlType="submit" loading={busy&&!pending} disabled={name.trim()===team.name}>{t('Save')}</Button></form>:<span>{team.name}</span>}</SettingRow>
      <SettingRow label={t('Owner')}><span>{team.owner_name}</span></SettingRow>
      {team.role&&<SettingRow label={t('My role')}><span>{t(TEAM_ROLES[team.role])}</span></SettingRow>}
      <SettingRow label={t('Storage')} hint={t('Used by the team’s cloud projects.')}><QuotaBar label={t('{n} projects',{n:team.projects})} used={detail.data.storage_bytes} limit={detail.data.storage_limit*1048576} format={bytes}/></SettingRow>
      <SettingRow inline label={t('Check shared memories')} hint={t('What members share waits for an administrator. Memories with commands or links always do.')}>
        <Toggle label={t('Check shared memories')} checked={team.share_review} disabled={!lead||busy} onChange={on=>void run(()=>api(teamApi(team.id),{method:'PATCH',...jsonBody({share_review:on})}))}/></SettingRow>
    </Panel>
    <Panel title={t('Leave or dissolve')} flush>
      <SettingRow inline label={t('Leave team')} hint={t(team.role==='owner'?'Hand over the team on the members page first.':'You lose access to the team’s projects.')}>
        <Button auto scale={.7} disabled={team.role==='owner'} onClick={()=>ask('leave')}>{t('Leave team')}</Button></SettingRow>
      {lead&&<SettingRow inline label={t('Dissolve team')} hint={team.projects>0?t('Delete its cloud projects or move them out first: {n} left.',{n:team.projects}):t('The team is removed for everyone.')}>
        <Button auto scale={.7} type="error" ghost disabled={team.projects>0} onClick={()=>ask('dissolve')}>{t('Dissolve team')}</Button></SettingRow>}
    </Panel>
    {pending&&<ConfirmModal title={t(pending==='leave'?'Leave team':'Dissolve team')} target={team.name}
      text={t(pending==='leave'?'You lose access to the team’s projects right away. Coming back takes a new invitation.':DISSOLVE_TEXT)}
      confirmLabel={t(pending==='leave'?'Leave team':'Dissolve team')} danger busy={busy} onCancel={()=>setPending(null)}
      onConfirm={()=>void run(()=>api(teamApi(team.id,pending==='leave'?`/members/${encodeURIComponent(auth.user.id)}`:''),{method:'DELETE'}),()=>onNavigate('overview'))}/>}
  </>
}
