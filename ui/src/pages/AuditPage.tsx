import { useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Eye } from '../icons'
import { api } from '../api'
import type { AuditEvent, Team, TeamRole } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { RowActions } from '../components/RowMenu'
import { Status } from '../components/Status'
import { Empty } from '../components/Empty'
import { Pagination } from '../components/Pagination'
import { DetailModal } from '../components/DetailModal'
import { usePaged } from '../hooks/usePaged'
import { useFitRows } from '../hooks/useFitRows'
import { formatDate, formatFull } from '../lib/format'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { TEAM_ROLES, teamApi } from '../components/TeamModals'

type AuditBatch={events:AuditEvent[];more:boolean}
const detailText=(v:unknown)=>typeof v==='string'?v||'—':JSON.stringify(v)

// What happens inside a team is worded for its administrators; the audit log of
// the platform shows the action as recorded.
const TEAM_ACTIONS:Record<string,string>={
  'team.create':'Created the team','team.update':'Changed the team settings','team.transfer':'Handed over the team',
  'team.member_add':'Added a member','team.member_role':'Changed a role','team.member_remove':'Removed a member','team.member_leave':'Left the team','team.member_join':'Joined the team',
  'team.invite':'Created an invitation','team.invite_withdraw':'Withdrew an invitation',
  'team.repo_add':'Added a repository','team.repo_remove':'Removed a repository','team.repo_address':'Added a repository address',
  'managed_project.create':'Created a cloud project','managed_project.publish':'Published a version','managed_project.delete':'Deleted a cloud project',
  'managed_project.sync':'Started a sync','managed_project.git_update':'Changed the sync settings','managed_project.git_sync':'Started a sync',
  'managed_project.team_add':'Moved a project into the team','managed_project.team_remove':'Moved a project out of the team',
  'rule.create':'Added a rule','rule.update':'Changed a rule','rule.status':'Published or turned off a rule','rule.delete':'Deleted a rule','rule.import':'Imported rules',
  'memory.create':'Added a memory','memory.update':'Changed a memory','memory.status':'Confirmed or archived a memory','memory.share':'Shared a memory','memory.share_decline':'Did not share a memory','memory.delete':'Deleted a memory',
  'memory.organize':'Had memories organized','memory.suggestion_apply':'Followed a suggestion about memories','memory.suggestion_ignore':'Skipped a suggestion about memories','memory.suggestion_undo':'Undid a suggestion about memories',
  'api_token.create':'Created a token','api_token.revoke':'Revoked a token',
}

// AuditPage lists audit events, newest first, of the platform or of one team.
// The server hands them out in batches; older ones load on request.
export function AuditPage({team}:{team?:Team}){
  const {t,language}=useI18n()
  const loadBatch=(offset:number)=>api<AuditBatch>(`${team?teamApi(team.id,'/audit'):'/api/v1/admin/audit-log'}?offset=${offset}`)
  const list=useResource(()=>loadBatch(0),[team?.id])
  const events=list.data?.events
  const [viewing,setViewing]=useState<AuditEvent|null>(null)
  const [loading,setLoading]=useState(false)
  const [error,setError]=useState('')
  // Page size follows the viewport height so the table fills the pane without a scrollbar.
  const body=useRef<HTMLTableSectionElement>(null)
  const fit=useFitRows(body,events?.length)
  const {page,setPage,paged,total,size}=usePaged(events||[],fit)
  const loadOlder=async()=>{
    if(loading||!events)return
    setLoading(true);setError('')
    try{
      const next=await loadBatch(events.length)
      // Events recorded in the meantime shift the offset, so a batch can
      // repeat rows already listed.
      list.setData(cur=>cur&&{more:next.more,events:[...cur.events,...next.events.filter(e=>!cur.events.some(c=>c.id===e.id))]})
    }catch(e){setError(t((e as Error).message))}
    finally{setLoading(false)}
  }
  if(!events)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  const ip=(e:AuditEvent)=>typeof e.metadata?.ip==='string'?e.metadata.ip:''
  const text=(v:unknown)=>typeof v==='string'?v:''
  const target=(e:AuditEvent)=>team?[text(e.metadata?.name)||text(e.metadata?.email),e.metadata?.role&&t(TEAM_ROLES[e.metadata.role as TeamRole]||'')].filter(Boolean).join(' · ')||'—':e.target_id?`${e.target_type} / ${e.target_id}`:e.target_type
  return <>
    <PageHeader title={t('Audit log')} description={t('Immutable record of authentication and privileged actions.')}/>
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Audit log')}>
      <table className="data-table fixed-table card-table audit-table">
        <thead><tr><th>{t('Time')}</th><th>{t('Actor')}</th><th>{t('Action')}</th><th>{t('Target')}</th><th>{t('Result')}</th><th/></tr></thead>
        <tbody ref={body}>{paged.map(event=><tr key={event.id}>
          <td className="c-extra">{formatDate(event.created_at,language)}</td>
          <td className="c-meta" title={event.actor||ip(event)}>{event.actor||<span className="audit-anon">{t('Not signed in')}{ip(event)&&<code>{ip(event)}</code>}</span>}</td>
          <td className="c-main">{TEAM_ACTIONS[event.action]&&team?t(TEAM_ACTIONS[event.action]):<code className="inline-code" title={event.action}>{event.action}</code>}</td>
          <td title={target(event)}>{target(event)}</td>
          <td className="c-side"><Status value={event.result}/></td>
          <td className="c-act"><RowActions items={[{label:t('View'),icon:<Eye/>,onAction:()=>setViewing(event)}]}/></td>
        </tr>)}</tbody>
      </table>
      {events.length===0&&<Empty title={t('No audit events')} text={t('Privileged actions will be recorded here.')}/>}
    </div>
    <Pagination total={total} page={page} onChange={setPage} size={size} extra={list.data?.more&&<button type="button" className="text-link strong" disabled={loading} onClick={()=>void loadOlder()}>{t(loading?'Loading…':'Load older records')}</button>}/>
    {error&&<p className="form-error">{error}</p>}
    {viewing&&<DetailModal title={t('Audit record')} onClose={()=>setViewing(null)} rows={[
      [t('Time'),formatFull(viewing.created_at,language)],
      [t('Actor'),viewing.actor||t('Not signed in')],
      [t('Action'),<code>{viewing.action}</code>],
      [t('Target'),<code>{target(viewing)}</code>],
      [t('Result'),<Status value={viewing.result}/>],
      ...Object.entries(viewing.metadata||{}).map(([name,value]):[string,React.ReactNode]=>[name,<code>{detailText(value)}</code>]),
    ]}/>}
  </>
}
