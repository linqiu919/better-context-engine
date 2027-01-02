import { useEffect, useRef, useState } from 'react'
import { Input, Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { DocTime, Download, Eye, Search } from '../icons'
import { api, jsonBody } from '../api'
import type { AuditEvent, Team, TeamRole } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { whole } from '../lib/checks'
import { PageHeader } from '../components/PageHeader'
import { RowActions, RowMenu } from '../components/RowMenu'
import { Status } from '../components/Status'
import { Empty } from '../components/Empty'
import { Pagination } from '../components/Pagination'
import { DetailModal } from '../components/DetailModal'
import { FormModal } from '../components/FormModal'
import { usePaged } from '../hooks/usePaged'
import { useFitRows } from '../hooks/useFitRows'
import { formatFull, formatRecent } from '../lib/format'
import { useResource, waiting } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { TEAM_ROLES, teamApi } from '../components/TeamModals'
import { Select } from '../components/Select'

const detailText=(v:unknown)=>typeof v==='string'?v||'—':JSON.stringify(v)
const text=(v:unknown)=>typeof v==='string'?v:''

const ACTIONS:Record<string,string>={
  'auth.login':'Logged in','auth.register':'Registered','auth.link':'Linked a login service','passkey.create':'Added a passkey','passkey.delete':'Deleted a passkey',
  'user.create':'Created a user','user.update':'Changed a user','user.email_change':'Changed their email','user.password_change':'Changed their password','user.sign_out_others':'Signed out their other devices','user.quota_reset':'Reset a quota','user.handover':'Handed over an account',
  'team.create':'Created the team','team.update':'Changed the team settings','team.transfer':'Handed over the team','team.delete':'Dissolved the team',
  'team.member_add':'Added a member','team.member_role':'Changed a role','team.member_remove':'Removed a member','team.member_leave':'Left the team','team.member_join':'Joined the team',
  'team.invite':'Created an invitation','team.invite_withdraw':'Withdrew an invitation',
  'team.repo_add':'Added a repository','team.repo_remove':'Removed a repository','team.repo_address':'Added a repository address',
  'managed_project.create':'Created a cloud project','managed_project.publish':'Published a version','managed_project.delete':'Deleted a cloud project',
  'managed_project.sync':'Started a sync','managed_project.git_update':'Changed the sync settings','managed_project.git_sync':'Started a sync',
  'managed_project.team_add':'Moved a project into the team','managed_project.team_remove':'Moved a project out of the team',
  'ace_project.delete':'Deleted a project','ace_project.auto_purge':'Cleaned up an idle project','ace_project.protection':'Changed the protection of a project',
  'rule.create':'Added a rule','rule.update':'Changed a rule','rule.status':'Published or turned off a rule','rule.delete':'Deleted a rule','rule.import':'Imported rules',
  'memory.create':'Added a memory','memory.update':'Changed a memory','memory.status':'Confirmed or archived a memory','memory.share':'Shared a memory','memory.share_decline':'Did not share a memory','memory.delete':'Deleted a memory',
  'memory.organize':'Had memories organized','memory.weekly':'Changed the weekly organizing','memory.suggestion_apply':'Followed a suggestion about memories','memory.suggestion_ignore':'Skipped a suggestion about memories','memory.suggestion_undo':'Undid a suggestion about memories',
  'api_token.create':'Created a token','api_token.revoke':'Revoked a token','ace_token.generate':'Generated a personal token',
  'system_settings.update':'Changed the system settings','retrieval_settings.update':'Changed the model or search settings','quota_settings.update':'Changed the default quotas','model_log_settings.update':'Changed the model log settings','audit_settings.update':'Changed how long the activity log is kept',
  'retrieval_settings.propose':'Proposed new settings','retrieval_settings.reject':'Rejected proposed settings','retrieval_settings.tune':'Tuned the search settings','retrieval_settings.test':'Tested settings','retrieval_settings.mark_stable':'Marked the settings as stable',
  'notify_channel.send':'Sent a test notification','announcement.publish':'Published an announcement','announcement.update':'Changed an announcement','announcement.delete':'Deleted an announcement','update.skip':'Skipped a version',
  'model_call.export':'Exported the model call log','model_call.view_content':'Viewed the content of a model call','audit.export':'Exported the activity log',
}
const GROUPS=[['','All actions'],['login','Login'],['users','Users'],['teams','Teams'],['projects','Projects'],['rules','Rules'],['memories','Memories'],['tokens','Access tokens'],['settings','System settings'],['logs','Logs']] as const
// What the log of one team can hold.
const TEAM_GROUPS=['','teams','projects','rules','memories','tokens','logs']
const RESULTS=[['','All results'],['failed','Not successful']] as const
const RANGES=[['24','Last 24 hours'],['168','Last 7 days'],['720','Last 30 days'],['2160','Last 90 days'],['','All time']] as const

type Filter={q:string;group:string;result:string;hours:string;team:string}
type Batch={filter:string;events:AuditEvent[];next:string}
const START:Filter={q:'',group:'',result:'',hours:'',team:''}
const filterQuery=({q,group,result,hours,team}:Filter)=>new URLSearchParams(Object.entries({q,group,result,team,since:hours&&new Date(Date.now()-Number(hours)*3600000).toISOString()}).filter(([,v])=>v)).toString()

// AuditPage lists what people did, newest first, on the platform or in one team.
// The server hands the events out in batches; older ones load on request.
export function AuditPage({team}:{team?:Team}){
  const {t,language}=useI18n()
  const path=team?teamApi(team.id,'/audit'):'/api/v1/admin/audit-log'
  const [filter,setFilter]=useState(START)
  const [search,setSearch]=useState('')
  const change=(next:Partial<Filter>)=>setFilter(cur=>({...cur,...next}))
  useEffect(()=>{const q=search.trim();if(q===filter.q)return;const timer=window.setTimeout(()=>change({q}),300);return()=>window.clearTimeout(timer)},[search,filter.q])
  const list=useResource<Batch>(()=>{const query=filterQuery(filter);return api<Omit<Batch,'filter'>>(`${path}?${query}`).then(v=>({...v,filter:query}))},[path,filter])
  const teams=useResource(()=>team?Promise.resolve([]):api<{teams:Team[]}>('/api/v1/teams?all=1').then(v=>v.teams),[team?.id])
  const events=list.data?.events
  const [viewing,setViewing]=useState<AuditEvent|null>(null)
  const [days,setDays]=useState<number|null>(null)
  const [busy,setBusy]=useState(false)
  // Page size follows the viewport height so the table fills the pane without a scrollbar.
  const body=useRef<HTMLTableSectionElement>(null)
  const loading=waiting(list,teams)
  const fit=useFitRows(body,`${loading} ${events?.length}`)
  const {page,setPage,paged,total,size}=usePaged(events||[],fit)
  useEffect(()=>setPage(1),[filter])
  const act=async(run:()=>Promise<void>)=>{
    if(busy)return
    setBusy(true)
    try{await run()}catch(e){toast.error(e)}finally{setBusy(false)}
  }
  const loadOlder=()=>act(async()=>{
    if(!list.data)return
    const {filter:query,next}=list.data
    const older=await api<Omit<Batch,'filter'>>(`${path}?${query}&cursor=${encodeURIComponent(next)}`)
    // The filter may have changed in the meantime.
    list.setData(cur=>cur&&cur.filter===query?{...cur,next:older.next,events:[...cur.events,...older.events]}:cur)
  })
  const download=(format:string)=>{
    const a=document.createElement('a')
    a.href=`${path}/export?format=${format}&${filterQuery(filter)}`;a.download='';a.click()
  }
  if(loading)return <Loading/>
  if(!events)return <LoadError error={list.error} onRetry={list.reload}/>
  const ip=(e:AuditEvent)=>text(e.metadata?.ip)
  const teamName=(e:AuditEvent)=>team?'':e.team_id?teams.data?.find(v=>v.id===e.team_id)?.name||e.team_id:''
  const about=(e:AuditEvent)=>[text(e.metadata?.name)||text(e.metadata?.username)||text(e.metadata?.email),e.metadata?.role&&t(TEAM_ROLES[e.metadata.role as TeamRole]||'')].filter(Boolean).join(' · ')
  const target=(e:AuditEvent)=>about(e)||(e.actor&&e.target_id===e.actor_id?e.actor:team?'—':[e.target_type,e.target_id].filter(Boolean).join(' / '))
  const select=(name:'group'|'result'|'hours',label:string,options:readonly (readonly [string,string])[])=>
    <Select label={t(label)} value={filter[name]} options={options.map(([v,text])=>[v,t(text)])} onChange={v=>change({[name]:v})}/>
  const find=t('Person or details'),filtered=!!(filter.q||filter.group||filter.result||filter.hours||filter.team)
  return <>
    <PageHeader title={t('Activity')} actions={<>
      <label className="table-search compact"><Search size={13}/><input type="search" value={search} onChange={e=>setSearch(e.target.value)} placeholder={find} aria-label={find}/></label>
      {!!teams.data?.length&&<Select label={t('Team')} value={filter.team} options={[['',t('Whole site')],...teams.data.map((v):[string,string]=>[v.id,v.name])]} onChange={team=>change({team})}/>}
      {select('group','Action',team?GROUPS.filter(([key])=>TEAM_GROUPS.includes(key)):GROUPS)}{select('result','Result',RESULTS)}{select('hours','Time',RANGES)}
      <RowMenu label={t('Export')} scale={.7} items={['CSV','JSON'].map(f=>({label:f,icon:<Download/>,onAction:()=>download(f.toLowerCase())}))}/>
      {!team&&<Button auto scale={.7} disabled={busy} onClick={()=>void act(async()=>setDays((await api<{days:number}>(SETTINGS_PATH)).days))}>{t('Log settings')}</Button>}
    </>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Activity')}>
      <table className="data-table fixed-table card-table audit-table">
        <thead><tr><th>{t('Time')}</th><th>{t('Actor')}</th><th>{t('Action')}</th><th>{t('Target')}</th><th>{t('Result')}</th><th/></tr></thead>
        <tbody ref={body}>{paged.map(event=><tr key={event.id}>
          <td className="c-extra">{formatRecent(event.created_at,language)}</td>
          <td className="c-meta" title={event.actor||ip(event)}>{event.actor||<span className="audit-anon">{t('Not signed in')}{ip(event)&&<code>{ip(event)}</code>}</span>}</td>
          <td className="c-main" title={event.action}>{ACTIONS[event.action]?t(ACTIONS[event.action]):<code className="inline-code">{event.action}</code>}</td>
          <td title={target(event)}>{target(event)}{teamName(event)&&teamName(event)!==target(event)&&<small className="audit-team">{teamName(event)}</small>}</td>
          <td className="c-side"><Status value={event.result}/></td>
          <td className="c-act"><RowActions items={[{label:t('View'),icon:<Eye/>,onAction:()=>setViewing(event)}]}/></td>
        </tr>)}</tbody>
      </table>
      {events.length===0&&<Empty icon={DocTime} title={t('No activity')} text={t(filtered?'Nothing matches. Try a longer period or fewer filters.':'Logins and changes will be recorded here.')}/>}
    </div>
    <Pagination total={total} page={page} onChange={setPage} size={size} extra={list.data?.next&&<button type="button" className="text-link strong" disabled={busy} onClick={()=>void loadOlder()}>{t(busy?'Loading…':'Load older records')}</button>}/>
    {days!==null&&<KeepModal days={days} onClose={()=>setDays(null)} onSaved={()=>{setDays(null);list.reload()}}/>}
    {viewing&&<DetailModal title={t('Audit record')} onClose={()=>setViewing(null)} rows={[
      [t('Time'),formatFull(viewing.created_at,language)],
      [t('Actor'),viewing.actor||t('Not signed in')],
      [t('Action'),<>{ACTIONS[viewing.action]&&t(ACTIONS[viewing.action])} <code>{viewing.action}</code></>],
      ...(teamName(viewing)?[[t('Team'),teamName(viewing)]] as [string,React.ReactNode][]:[]),
      [t('Target'),<code>{viewing.target_id?`${viewing.target_type} / ${viewing.target_id}`:viewing.target_type}</code>],
      [t('Result'),<Status value={viewing.result}/>],
      ...Object.entries(viewing.metadata||{}).map(([name,value]):[string,React.ReactNode]=>[name,<code>{detailText(value)}</code>]),
    ]}/>}
  </>
}

const SETTINGS_PATH='/api/v1/admin/settings/audit'
const MIN_DAYS=30,MAX_DAYS=3650

function KeepModal({days,onClose,onSaved}:{days:number;onClose:()=>void;onSaved:()=>void}){
  const {t}=useI18n()
  const [value,setValue]=useState(String(days))
  const n=Number(value)
  const check=useCheck({days:whole(t,t('Days to keep'),value,MIN_DAYS,MAX_DAYS)})
  return <FormModal title={t('Log settings')} text={t('Older records are deleted, also after shortening this. The change itself is recorded.')} submitLabel={t('Save')}
    check={check} disabled={n===days} onClose={onClose}
    onSubmit={async()=>{await api(SETTINGS_PATH,{method:'PATCH',...jsonBody({days:n})});onSaved()}}>
    <TextField number autoFocus label={t('Keep records for (days, 30–3650)')} min={MIN_DAYS} max={MAX_DAYS} value={value} onChange={setValue} error={check.of('days')}/>
  </FormModal>
}
