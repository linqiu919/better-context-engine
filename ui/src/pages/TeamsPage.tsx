import { useState } from 'react'
import { Input, Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { Edit2, Plus, Trash2, Users } from '../icons'
import { api, jsonBody } from '../api'
import type { AuthState } from '../nav'
import type { Team, TeamDetail, User } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need, whole } from '../lib/checks'
import { ConfirmModal } from '../components/ConfirmModal'
import { Drawer } from '../components/Drawer'
import { Empty } from '../components/Empty'
import { FormModal } from '../components/FormModal'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { Pagination } from '../components/Pagination'
import { RowActions } from '../components/RowMenu'
import { CreateTeamModal, TEAM_NAME_MAX, teamApi } from '../components/TeamModals'
import { usePaged } from '../hooks/usePaged'
import { useResource, waiting } from '../hooks/useResource'
import { bytes } from '../lib/format'
import { DISSOLVE_TEXT } from './TeamSettingsPage'
import { TeamMembersPage } from './TeamMembersPage'

const MAX_STORAGE_MB=1048576

// TeamsPage (admin) manages every team of the platform and who is in it.
export function TeamsPage({auth,onTeams}:{auth:AuthState;onTeams:()=>Promise<void>}){
  const {t}=useI18n()
  const list=useResource(()=>api<{teams:TeamDetail[]}>('/api/v1/teams?all=1').then(v=>v.teams),[])
  const users=useResource(()=>api<{users:User[]}>('/api/v1/admin/users').then(v=>v.users.filter(u=>!u.disabled)),[])
  const [creating,setCreating]=useState(false)
  const [opened,setOpened]=useState('')
  const [editing,setEditing]=useState<TeamDetail|null>(null)
  const [dissolving,setDissolving]=useState<Team|null>(null)
  const [busy,setBusy]=useState(false)
  const pager=usePaged(list.data||[],15)
  const changed=async()=>{list.reload();await onTeams()}
  const dissolve=async()=>{
    if(!dissolving||busy)return
    setBusy(true)
    try{await api(teamApi(dissolving.id),{method:'DELETE'});setDissolving(null);void changed();toast.ok('Team dissolved')}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  if(waiting(list,users))return <Loading/>
  if(!list.data||!users.data)return <LoadError error={list.error||users.error} onRetry={()=>{list.reload();users.reload()}}/>
  const open=list.data.find(v=>v.id===opened)
  return <>
    <PageHeader title={t('Teams')} actions={<Button auto scale={.7} type="secondary" icon={<Plus/>} onClick={()=>setCreating(true)}>{t('New team')}</Button>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {!list.data.length?<Empty icon={Users} title={t('No teams yet.')} text={t('Members of a team share its cloud projects and repositories.')}/>
    :<div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Teams')}>
      <table className="data-table fixed-table card-table teams-table">
        <thead><tr><th>{t('Name')}</th><th>{t('Owner')}</th><th className="num wide-only">{t('Members')}</th><th className="num wide-only">{t('Projects')}</th><th className="num wide-only">{t('Searches, 30 days')}</th><th className="num wide-only">{t('Enhancements, 30 days')}</th><th>{t('Storage')}</th><th/></tr></thead>
        <tbody>{pager.paged.map(v=><tr key={v.id}>
          <td className="c-main"><strong className="cut" title={v.name}>{v.name}</strong></td>
          <td className="c-side" title={v.owner_name}>{v.owner_name}</td>
          <td className="num wide-only">{v.members}</td>
          <td className="num wide-only">{v.projects}</td>
          <td className="num wide-only">{v.searches.toLocaleString('en')}</td>
          <td className="num wide-only">{v.enhances.toLocaleString('en')}</td>
          <td className="c-meta">{bytes(v.storage_bytes)} / {bytes(v.storage_limit*1048576)}</td>
          <td className="c-act"><RowActions items={[
            {label:t('Members'),icon:<Users/>,onAction:()=>setOpened(v.id)},
            {label:t('Edit'),icon:<Edit2/>,onAction:()=>setEditing(v)},
            {label:t('Dissolve'),icon:<Trash2/>,danger:true,disabled:v.projects>0,title:v.projects>0?t('Delete its cloud projects or move them out first: {n} left.',{n:v.projects}):undefined,onAction:()=>{setDissolving(v)}},
          ]}/></td>
        </tr>)}</tbody>
      </table>
    </div>}
    <Pagination total={pager.total} page={pager.page} onChange={pager.setPage} size={pager.size}/>
    {creating&&<CreateTeamModal users={users.data} me={auth.user.id} onClose={()=>setCreating(false)} onCreated={()=>{setCreating(false);void changed()}}/>}
    {editing&&<EditTeamModal team={editing} onClose={()=>setEditing(null)} onSaved={()=>{setEditing(null);void changed()}}/>}
    {open&&<Drawer title={open.name} onClose={()=>setOpened('')}><div className="drawer-members"><TeamMembersPage team={open} auth={auth} users={users.data} onTeams={changed}/></div></Drawer>}
    {dissolving&&<ConfirmModal title={t('Dissolve team')} target={dissolving.name} text={t(DISSOLVE_TEXT)} confirmLabel={t('Dissolve')} danger busy={busy} onCancel={()=>setDissolving(null)} onConfirm={()=>void dissolve()}/>}
  </>
}

function EditTeamModal({team,onClose,onSaved}:{team:TeamDetail;onClose:()=>void;onSaved:()=>void}){
  const {t}=useI18n()
  const [name,setName]=useState(team.name)
  const [limit,setLimit]=useState(team.storage_limit_mb?String(team.storage_limit_mb):'')
  const check=useCheck({name:need(t,t('Team name'),name),limit:whole(t,t('Storage limit (MB)'),limit,0,MAX_STORAGE_MB,true)})
  return <FormModal title={t('Edit team')} target={team.name} submitLabel={t('Save')} check={check} onClose={onClose}
    onSubmit={async()=>{await api(teamApi(team.id),{method:'PATCH',...jsonBody({name,storage_limit_mb:Number(limit)||0})});onSaved()}}>
    <TextField autoFocus label={t('Team name')} maxLength={TEAM_NAME_MAX} value={name} onChange={setName} error={check.of('name')}/>
    <TextField number optional label={t('Storage limit (MB)')} min={0} max={MAX_STORAGE_MB} placeholder={team.storage_limit_mb?undefined:`${t('Default')} ${team.storage_limit}`} value={limit} onChange={setLimit} error={check.of('limit')} hint={t('Leave blank to use the default for teams.')}/>
  </FormModal>
}
