import { useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { Activity, Archive, Clock, FileMinus, FilePlus, List, PieChart, RefreshCw, TrendingUp, XCircle } from '@geist-ui/icons'
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { api } from '../api'
import type { BceProject, BceUsageDay, IndexJob, ManagedProject, MetricPoint, Overview, ProjectRow, QuotaStatus } from '../types'
import type { Page } from '../nav'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { NoticeMenu, type Notice } from '../components/NoticeMenu'
import { QuotaBar } from '../components/QuotaBar'
import { Segmented } from '../components/Segmented'
import { chartPx, chartXAxis, chartAxis, chartTooltip } from '../components/chartTheme'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { projectStatus } from '../lib/indexState'
import { bytes, clock, compact, formatRecent, ms, projectLabel } from '../lib/format'
import { UsageTrend, usageDays, usageTotal, useUsageChange } from './usageShared'

const RECENT=5
type Navigate=(page:Page)=>void
const quotaRows=(q:QuotaStatus):[string,number,number][]=>[
  ['Retrieval',q.usage.retrieval,q.limits.daily_retrieval],
  ['Enhance',q.usage.enhance,q.limits.daily_enhance],
  ['Upload',q.usage.upload,q.limits.daily_upload],
]

export function OverviewPage({refresh,onNavigate}:{refresh:number;onNavigate:Navigate}){
  const {t}=useI18n()
  const change=useUsageChange()
  const core=useResource(()=>Promise.all([
    api<Overview>('/api/v1/overview?scope=me'),
    api<{daily:BceUsageDay[]}>('/api/v1/me/ace-usage?days=14'),
    api<{projects:BceProject[]}>('/api/v1/me/ace-projects'),
    api<{projects:ManagedProject[]}>('/api/v1/me/managed-projects'),
  ]).then(([mine,usage,mcp,managed])=>({
    mine,days:usageDays(usage.daily||[],14),
    projects:([...mcp.projects,...managed.projects] as ProjectRow[]).sort((a,b)=>Date.parse(b.updated_at)-Date.parse(a.updated_at)),
  })),[refresh])
  const quota=useResource(()=>api<QuotaStatus>('/api/v1/me/quota'),[refresh])
  const data=core.data
  if(!data)return core.error?<LoadError error={core.error} onRetry={core.reload}/>:<Loading/>
  const {mine,days,projects}=data
  const week=days.slice(7),before=days.slice(0,7)
  if(!projects.length&&usageTotal(days,'all')===0)return <div className="page-stack">
    <PageHeader title={t('Overview')}/>
    {core.error&&<LoadError error={core.error} onRetry={core.reload}/>}
    <FirstSteps onNavigate={onNavigate}/>
  </div>
  const searches=usageTotal(week,'retrieval'),tokens=usageTotal(week,'retrieval','units')
  const notices:Notice[]=projects.filter(p=>p.git?.status==='error').map(p=>({
    key:p.id||p.name,tone:'bad',title:t('{name} failed to sync',{name:projectLabel(p.name,p.branch)}),text:p.git?.last_error||t('Sync failed'),action:t('Resolve'),onAction:()=>onNavigate('repositories'),
  }))
  if(quota.data&&!quota.data.unlimited){
    for(const [label,used,limit] of quotaRows(quota.data))if(limit>0&&used/limit>=.8)notices.push({
      key:label,tone:used>=limit?'bad':'warn',title:t('{name} quota {p}% used',{name:t(label),p:Math.min(100,Math.round(used/limit*100))}),text:t('Resets at midnight Beijing time.'),action:t('View usage'),onAction:()=>onNavigate('mcp-usage'),
    })
    const used=quota.data.usage.storage_bytes,limit=quota.data.limits.storage_limit_mb*1048576
    if(limit>0&&used/limit>=.8)notices.push({key:'storage',tone:used>=limit?'bad':'warn',title:t('{name} quota {p}% used',{name:t('Storage'),p:Math.min(100,Math.round(used/limit*100))}),text:t('Delete projects no longer in use to free up space.'),action:t('View projects'),onAction:()=>onNavigate('repositories')})
  }
  return <div className="page-stack">
    <PageHeader title={t('Overview')} actions={notices.length>0&&<NoticeMenu label={t('{n} to review',{n:notices.length})} items={notices}/>}/>
    {core.error&&<LoadError error={core.error} onRetry={core.reload}/>}
    <div className="kpi-row">
      <div className="kpi"><span>{t('Searches, last 7 days')}</span><strong>{searches.toLocaleString('en')}</strong><small>{change(searches,usageTotal(before,'retrieval'),7)}</small></div>
      <div className="kpi"><span>{t('Context returned')}</span><strong>{compact(tokens)}</strong><small>{searches?t('Tokens, {n} per search',{n:compact(tokens/searches)}):t('Tokens')}</small></div>
      <div className="kpi"><span>{t('My search P95')}</span><strong>{mine.latency_points?.length?ms(mine.search_p95_ms):'—'}</strong><small>{mine.latency_points?.length?t('Last 24 hours, P50 {v}',{v:ms(mine.search_p50_ms)}):t('No searches in the last 24 hours')}</small></div>
      <div className="kpi"><span>{t('Projects')}</span><strong>{mine.repositories}</strong><small>{t('{n} files, {size}',{n:mine.files.toLocaleString('en'),size:bytes(mine.storage_bytes)})}</small></div>
    </div>
    <div className="overview-row">
      <Panel title={t('Calls, last 14 days')} icon={Activity} actions={<button type="button" className="text-link" onClick={()=>onNavigate('mcp-usage')}>{t('View usage')}</button>}><UsageTrend rows={days}/></Panel>
      <Panel title={t('Today’s quota')} icon={PieChart} info={t('Daily counters reset at midnight Beijing time.')}>
        {!quota.data?quota.error?<LoadError error={quota.error} onRetry={quota.reload}/>:<Loading/>:<QuotaList quota={quota.data}/>}
      </Panel>
    </div>
    <div className="overview-row">
      <RecentProjects projects={projects} onNavigate={onNavigate}/>
      <RecentUpdates refresh={refresh}/>
    </div>
    <LatencyPanel mine={mine} refresh={refresh}/>
  </div>
}

function FirstSteps({onNavigate}:{onNavigate:Navigate}){
  const {t}=useI18n()
  const steps:[string,string,React.ReactNode][]=[
    ['Create an access token','Clients use it to connect to BCE.',<Button auto scale={.7} type="secondary" onClick={()=>onNavigate('account')}>{t('Create')}</Button>],
    ['Connect an MCP client','Add the configuration to your editor or agent.',<Button auto scale={.7} onClick={()=>window.open('#mcp','_blank','noopener')}>{t('View configuration')}</Button>],
    ['Run the first search','The project is indexed automatically; large projects take longer.',null],
  ]
  return <Panel title={t('Get started in three steps')} icon={List} flush>
    <ol className="first-steps">{steps.map(([title,text,action])=><li key={title}><div><strong>{t(title)}</strong><small>{t(text)}</small></div>{action}</li>)}</ol>
  </Panel>
}

// Administrators have no limits, so they see plain counts instead of bars.
function QuotaList({quota}:{quota:QuotaStatus}){
  const {t}=useI18n()
  if(quota.unlimited)return <>
    <dl className="usage-counts">
      {quotaRows(quota).map(([label,used])=><div key={label}><dt>{t(label)}</dt><dd>{used.toLocaleString('en')}</dd></div>)}
      <div><dt>{t('Storage')}</dt><dd>{bytes(quota.usage.storage_bytes)}</dd></div>
    </dl>
    <p className="quota-note">{t('Administrator accounts are not subject to quotas.')}</p>
  </>
  return <div className="quota-list">
    {quotaRows(quota).map(([label,used,limit])=><QuotaBar key={label} label={t(label)} used={used} limit={limit}/>)}
    <QuotaBar label={t('Storage')} used={quota.usage.storage_bytes} limit={quota.limits.storage_limit_mb*1048576} format={bytes}/>
  </div>
}

function RecentProjects({projects,onNavigate}:{projects:ProjectRow[];onNavigate:Navigate}){
  const {t,language}=useI18n()
  const counts=new Map<string,number>()
  for(const p of projects){const s=projectStatus(p);if(s)counts.set(s.label,(counts.get(s.label)||0)+1)}
  const summary=['Ready','Indexing','Uploading','Syncing','Unpublished','Sync failed'].filter(l=>counts.has(l)).map(l=>t('{n} {status}',{n:counts.get(l)!,status:t(l)})).join(language==='zh'?'，':', ')
  return <Panel title={t('Recent projects')} icon={Archive} sub={summary} flush actions={<button type="button" className="text-link" onClick={()=>onNavigate('repositories')}>{t('All projects')}</button>}>
    {projects.length===0?<p className="panel-note">{t('No BCE projects yet.')}</p>
    :<div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Recent projects')}>
      <table className="data-table fixed-table card-table recent-projects">
        <thead><tr><th>{t('Project')}</th><th>{t('Status')}</th><th className="num wide-only">{t('Files')}</th><th className="num">{t('Last active')}</th></tr></thead>
        <tbody>{projects.slice(0,RECENT).map(p=>{const s=projectStatus(p);return <tr key={p.id||`${p.name}\n${p.branch||''}`}>
          <td className="c-main"><div className="cell-line"><strong title={p.name}>{p.name}</strong>{p.branch&&<small>{p.branch}</small>}</div></td>
          <td className="c-side"><div className="cell-line">{s?<span className="state"><i className={`status-dot ${s.tone}`}/>{t(s.label)}{s.pct!==undefined&&` ${s.pct}%`}</span>:'—'}
            {s?.tone==='bad'&&<span className="state-why">{p.git?.last_error&&<small title={p.git.last_error}>{p.git.last_error}</small>}<button type="button" className="text-link strong" onClick={()=>onNavigate('repositories')}>{t('Resolve')}</button></span>}</div></td>
          <td className="num wide-only c-act" data-label={t('Files')}>{p.file_count.toLocaleString('en')}</td>
          <td className="num c-meta">{formatRecent(p.updated_at,language)}</td>
        </tr>})}</tbody>
      </table>
    </div>}
  </Panel>
}

// RecentUpdates lists the last index updates. Files are content-addressed, so
// an edited file counts once as added and once as removed, as in a diff.
function RecentUpdates({refresh}:{refresh:number}){
  const {t,language}=useI18n()
  const jobs=useResource(()=>api<{jobs:IndexJob[]|null}>('/api/v1/activity').then(v=>v.jobs||[]),[refresh])
  const rows=(jobs.data||[]).filter(j=>j.status==='failed'||j.files_added+j.files_updated+j.files_deleted>0).slice(0,RECENT)
  return <Panel title={t('Recent index updates')} icon={Clock} flush>
    {!jobs.data?<div className="panel-note">{jobs.error?<LoadError error={jobs.error} onRetry={jobs.reload}/>:<Loading/>}</div>
    :!rows.length?<p className="panel-note">{t('No index updates yet.')}</p>
    :<ul className="update-feed">{rows.map(j=>{
      const [,name=j.repository,branch='']=/^(.*) \(([^()]*)\)$/.exec(j.repository)||[]
      const added=j.files_added+j.files_updated,removed=j.files_deleted,failed=j.status==='failed'
      const [Icon,tone]=failed?[XCircle,'bad'] as const:added&&removed?[RefreshCw,'blue'] as const:added?[FilePlus,'ok'] as const:[FileMinus,'bad'] as const
      const title=[added&&t('{n} files added or updated',{n:added.toLocaleString('en')}),removed&&t('{n} files removed or replaced',{n:removed.toLocaleString('en')})].filter(Boolean).join(language==='zh'?'，':', ')
      return <li key={j.id}>
        <i className={`update-icon ${tone}`}><Icon size={15}/></i>
        <div>
          <p><strong>{name}</strong>{branch&&<small>{branch}</small>}<time>{formatRecent(j.created_at,language)}</time></p>
          {failed?<small className="update-error" title={j.error}>{t('Update failed')}{j.error&&`: ${j.error}`}</small>
          :<small className="file-diff" title={title}>{added>0&&<ins>+{added.toLocaleString('en')}</ins>}{removed>0&&<del>−{removed.toLocaleString('en')}</del>}{t('files')}</small>}
        </div>
      </li>
    })}</ul>}
  </Panel>
}

// LatencyPanel shows everyone's searches by default; "Mine" narrows to the
// caller's own, which the page has already loaded.
function LatencyPanel({mine,refresh}:{mine:Overview;refresh:number}){
  const {t}=useI18n()
  const [scope,setScope]=useState<'all'|'me'>('all')
  const site=useResource(()=>api<Overview>('/api/v1/overview'),[refresh])
  const data=scope==='me'?mine:site.data
  return <Panel title={t('Search latency')} icon={TrendingUp} info={t('Searches of the last 24 hours, excluding the time spent on first-time indexing.')}
    actions={<Segmented value={scope} onChange={setScope} label={t('Latency scope')} options={[['all',t('Site-wide')],['me',t('Mine')]] as const}/>}>
    {!data?site.error?<LoadError error={site.error} onRetry={site.reload}/>:<Loading/>
    :<LatencyChart points={data.latency_points||[]} empty={scope==='me'?t('No searches of yours in the last 24 hours.'):undefined} summary={[['P50',data.search_p50_ms],['P95',data.search_p95_ms],['P99',data.search_p99_ms]]}/>}
  </Panel>
}

function LatencyChart({points,summary,empty}:{points:MetricPoint[];summary:[string,number][];empty?:string}){
  const {t,language}=useI18n()
  const data=points.map(p=>({time:new Date(p.timestamp).getTime(),value:Math.round(p.value)}))
  return <div className="latency-chart overview-latency">
    <div className="chart-area">
      {data.length===0?<div className="chart-empty">{empty||t('No latency samples yet. Run a search to record one.')}</div>:
      <ResponsiveContainer width="100%" height="100%">
        <AreaChart data={data} margin={{top:10,right:chartPx(14),left:0,bottom:0}}>
          <CartesianGrid stroke="currentColor" strokeOpacity={.07} vertical={false}/>
          <XAxis dataKey="time" type="number" scale="time" domain={['dataMin','dataMax']} tickFormatter={(v:number)=>clock(v,language)} minTickGap={48} {...chartXAxis()}/>
          <YAxis tickFormatter={v=>ms(Number(v))} width={chartPx(58)} {...chartAxis}/>
          <Tooltip formatter={(v)=>[ms(Number(v)),t('Latency')]} labelFormatter={(v)=>clock(Number(v),language)} cursor={{stroke:'var(--line-strong)'}} {...chartTooltip}/>
          <Area type="monotone" dataKey="value" stroke="var(--c1)" strokeWidth={2} fill="var(--c1)" fillOpacity={.1} dot={data.length<3?{r:3,fill:'var(--c1)',strokeWidth:0}:false} activeDot={{r:3}} isAnimationActive={false}/>
        </AreaChart>
      </ResponsiveContainer>}
    </div>
    {data.length>0&&<div className="latency-summary">{summary.map(([label,value])=><span key={label}>{label}<strong>{ms(value)}</strong></span>)}</div>}
  </div>
}
