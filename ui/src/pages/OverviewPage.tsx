import { useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { Box, Clock, CodeBox, Info, Search, Warning, X } from '../icons'
import { Area, CartesianGrid, ComposedChart, Line, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { api, jsonBody } from '../api'
import type { BceUsageDay, IndexJob, LatencyProfile, Overview, QuotaStatus } from '../types'
import { projectPath, settingsPath } from '../nav'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { QuotaBar } from '../components/QuotaBar'
import { Segmented } from '../components/Segmented'
import { InfoTip } from '../components/InfoTip'
import { chartPx, chartXAxis, chartAxis, chartTooltip } from '../components/chartTheme'
import { useResource, waiting } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { bytes, clock, compact, formatRecent, ms, projectLabel } from '../lib/format'
import type { ProjectList } from '../lib/projects'
import { SETUP_NOTES, SETUP_PATH, type SetupView } from '../lib/setup'
import { USAGE_ENDPOINTS, UsageTrend, usageColor, usageDays, usageTotal, useUsageChange } from './usageShared'

const TOP=6
type Navigate=(path:string)=>void
// A reminder from the server (hide) can be put away for good.
type Todo={key:string;title:string;text:string;action?:string;path?:string;run?:()=>void;tip?:boolean;hide?:boolean}
const quotaRows=(q:QuotaStatus):[string,number,number][]=>[
  ['Retrieval',q.usage.retrieval,q.limits.daily_retrieval],
  ['Enhance',q.usage.enhance,q.limits.daily_enhance],
  ['Upload',q.usage.upload,q.limits.daily_upload],
]

// OverviewPage: what needs attention, the key figures, then how the account
// used BCE lately.
export function OverviewPage({refresh,list,missingCalls,admin,onSetup,onNavigate}:{refresh:number;admin:boolean;onSetup:()=>void;missingCalls?:number;list:ProjectList;onNavigate:Navigate}){
  const {t}=useI18n()
  const change=useUsageChange()
  const core=useResource(()=>Promise.all([
    api<Overview>('/api/v1/overview?scope=me'),
    api<{daily:BceUsageDay[]}>('/api/v1/me/ace-usage?days=14'),
  ]).then(([mine,usage])=>({mine,days:usageDays(usage.daily||[],14)})),[refresh])
  const quota=useResource(()=>api<QuotaStatus>('/api/v1/me/quota'),[refresh])
  const setup=useResource(()=>admin?api<SetupView>(SETUP_PATH).then(v=>v.todos):Promise.resolve([]),[refresh,admin])
  const data=core.data
  if(waiting(core,quota,setup))return <Loading/>
  if(!data)return <LoadError error={core.error} onRetry={core.reload}/>
  const {mine,days}=data
  const week=days.slice(7),before=days.slice(0,7)
  const missing:Todo[]=missingCalls?[{key:'model-calls',title:t('{n} model calls are missing from this log.',{n:missingCalls}),text:t('The database could not store them.'),action:t('View'),path:settingsPath('audit','calls')}]:[]
  const resume=()=>{api(SETUP_PATH,{method:'PATCH',...jsonBody({state:'open'})}).then(onSetup,e=>{toast.error(e);setup.reload()})}
  const hide=(key:string)=>{setup.setData(v=>v&&v.filter(n=>n.key!==key));api(SETUP_PATH,{method:'PATCH',...jsonBody({hide_todo:key})}).catch(setup.reload)}
  const notes:Todo[]=(setup.data||[]).filter(n=>SETUP_NOTES[n.key]).map(({key,level})=>{const {title,text,action,path}=SETUP_NOTES[key];return {key,title:t(title),text:t(text),action:action&&t(action),path,run:key==='setup'?resume:undefined,tip:level==='tip',hide:true}})
  const todoList=(items:Todo[])=>items.length>0&&<ul className="todo-list">{items.map(i=><li key={i.key} className={i.tip?'tip':undefined}>{i.tip?<Info size={18}/>:<Warning size={18}/>}<strong>{i.title}</strong><small title={i.text}>{i.text}</small>
    {i.action&&<Button auto scale={.7} onClick={()=>i.run?i.run():onNavigate(i.path!)}>{i.action}</Button>}
    {i.hide&&<button type="button" className="icon-toggle" aria-label={t('Dismiss')} title={t('Dismiss')} onClick={()=>hide(i.key)}><X size={14}/></button>}</li>)}</ul>
  if(!list.rows.length&&usageTotal(days,'all')===0)return <>
    <PageHeader title={t('Overview')}/>
    {core.error&&<LoadError error={core.error} onRetry={core.reload}/>}
    {todoList([...missing,...notes])}
    <FirstSteps onNavigate={onNavigate}/>
  </>
  const searches=usageTotal(week,'retrieval'),tokens=usageTotal(week,'retrieval','units')
  const todos:Todo[]=[...missing,...list.rows.filter(p=>p.git?.status==='error').map(p=>({
    key:p.id||p.name,title:t('{name} failed to sync',{name:projectLabel(p.name,p.branch)}),text:p.git?.last_error||t('Sync failed'),action:t('Resolve'),path:projectPath(p.name),
  }))]
  if(quota.data&&!quota.data.unlimited){
    const storage=quota.data.limits.storage_limit_mb*1048576
    const near=(label:string,used:number,limit:number,text:string,action:string,path:string)=>{if(limit>0&&used/limit>=.8)todos.push({key:label,title:t('{name} quota {p}% used',{name:t(label),p:Math.min(100,Math.round(used/limit*100))}),text:t(text),action:t(action),path})}
    for(const [label,used,limit] of quotaRows(quota.data))near(label,used,limit,'Resets at midnight Beijing time.','View usage',settingsPath('usage'))
    near('Storage',quota.data.usage.storage_bytes,storage,'Delete projects no longer in use to free up space.','View projects','projects')
  }
  return <>
    <PageHeader title={t('Overview')}/>
    {core.error&&<LoadError error={core.error} onRetry={core.reload}/>}
    {todoList([...todos,...notes])}
    <div className="stats">
      <div><span><Search size={15}/>{t('Searches, last 7 days')}</span><strong>{searches.toLocaleString('en')}</strong><small>{change(searches,usageTotal(before,'retrieval'),7)}</small></div>
      <div><span><CodeBox size={15}/>{t('Context returned')}</span><strong>{compact(tokens)}</strong><small>{searches?t('Tokens, {n} per search',{n:compact(tokens/searches)}):t('Tokens')}</small></div>
      <div><span><Clock size={15}/>{t('My search P95')}</span><strong>{mine.latency_points?.length?ms(mine.search_p95_ms):'—'}</strong><small>{mine.latency_points?.length?t('Last 24 hours, P50 {v}',{v:ms(mine.search_p50_ms)}):t('No searches in the last 24 hours')}</small></div>
      <div><span><Box size={15}/>{t('Projects')}</span><strong>{list.projects.length}</strong><small>{t('{n} files, {size}',{n:mine.files.toLocaleString('en'),size:bytes(mine.storage_bytes)})}</small></div>
    </div>
    <div className="overview-grid">
      <section><h2>{t('Calls, last 14 days')}</h2><UsageTrend rows={days}/></section>
      <section className="overview-quota"><header><h2>{t(quota.data?.unlimited?'Today usage':'Today’s quota')}</h2>{quota.data&&<small>{t(quota.data.unlimited?'No limits for administrators':'Resets at midnight, Beijing time')}</small>}</header>
        {quota.data?<QuotaToday quota={quota.data}/>:<LoadError error={quota.error} onRetry={quota.reload}/>}
      </section>
      <LatencySection mine={mine}/>
      <section><h2>{t('Searches by project, last 7 days')}</h2><ProjectBars rows={mine.project_searches||[]} searched={searches>0} onNavigate={onNavigate}/></section>
    </div>
    <section className="overview-updates"><h2>{t('Recent index updates')}</h2><RecentUpdates rows={mine.recent_updates||[]}/></section>
  </>
}

function FirstSteps({onNavigate}:{onNavigate:Navigate}){
  const {t}=useI18n()
  const steps:[string,string,React.ReactNode][]=[
    ['Copy your access token','Clients use it to connect to BCE.',<Button auto scale={.7} type="secondary" onClick={()=>onNavigate(settingsPath('tokens'))}>{t('Access tokens')}</Button>],
    ['Connect an MCP client','Add the configuration to your editor or agent.',<Button auto scale={.7} onClick={()=>window.open('#mcp','_blank','noopener')}>{t('View configuration')}</Button>],
    ['Run the first search','The project is indexed automatically; large projects take longer.',null],
  ]
  return <section className="first-run"><h2>{t('Get started in three steps')}</h2>
    <ol className="first-steps">{steps.map(([title,text,action])=><li key={title}><div><strong>{t(title)}</strong><small>{t(text)}</small></div>{action}</li>)}</ol>
  </section>
}

// QuotaToday shows the day as rings in the colors of the chart beside it: one
// ring per quota and how far it is used. Administrators have no limits, so one
// ring shows what today's calls were.
const RING=160
function QuotaToday({quota:{usage,limits,unlimited}}:{quota:QuotaStatus}){
  const {t}=useI18n()
  const limit={retrieval:limits.daily_retrieval,upload:limits.daily_upload,enhance:limits.daily_enhance}
  const label={retrieval:'Retrieval',upload:'Upload',enhance:'Enhance'}
  const total=USAGE_ENDPOINTS.reduce((sum,e)=>sum+usage[e],0)
  const arc=(e:typeof USAGE_ENDPOINTS[number],r:number,width:number,share:number,from=0)=>{
    const round=2*Math.PI*r
    return share>0&&<circle key={e} className="arc" r={r} strokeWidth={width} strokeLinecap={unlimited?'butt':'round'} stroke={usageColor[e]} strokeDasharray={`${share*round} ${round}`} transform={`rotate(${from*360-90})`}/>
  }
  let from=0
  return <div className="quota-today">
    <div className="quota-calls">
      <svg viewBox={`${-RING/2} ${-RING/2} ${RING} ${RING}`} aria-hidden="true">
        {unlimited?<><circle className="track" r={70} strokeWidth={14}/>
          {USAGE_ENDPOINTS.map(e=>{const share=total?usage[e]/total:0,start=from,gap=share<1?.006:0;from+=share;return arc(e,70,14,Math.max(0,share-gap),start)})}
          <text className="sum" y={4}>{compact(total)}</text><text y={26}>{t('calls today')}</text></>
        :USAGE_ENDPOINTS.map((e,i)=><g key={e}><circle className="track" r={72-i*17} strokeWidth={11}/>{arc(e,72-i*17,11,limit[e]>0?Math.min(1,usage[e]/limit[e]):0)}</g>)}
      </svg>
      <ul>{USAGE_ENDPOINTS.map(e=>{const share=!unlimited&&limit[e]>0?usage[e]/limit[e]:0;return <li key={e} className={share>=1?'over':share>=.8?'near':undefined}>
        <span><i className="usage-dot" style={{background:usageColor[e]}}/>{t(label[e])}</span><p><strong>{compact(usage[e])}</strong>{!unlimited&&<small> / {compact(limit[e])}</small>}</p></li>})}</ul>
    </div>
    {unlimited?<div className="quota-storage"><span>{t('Storage')}</span><strong>{bytes(usage.storage_bytes)}</strong></div>
    :<div className="quota-storage"><QuotaBar label={t('Storage')} used={usage.storage_bytes} limit={limits.storage_limit_mb*1048576} format={bytes}/></div>}
  </div>
}

// ProjectBars compares the projects searched most. The server counts them
// since 0.6.0, so right after the upgrade there may be searches but no bars.
function ProjectBars({rows,searched,onNavigate}:{rows:{name:string;count:number}[];searched:boolean;onNavigate:Navigate}){
  const {t}=useI18n()
  if(!rows.length)return <p className="chart-empty">{t(searched?'Counting starts with this version; your next search shows up here.':'No searches in the last 7 days')}</p>
  return <ul className="project-bars">{rows.slice(0,TOP).map(r=><li key={r.name}><a href={'#'+projectPath(r.name)} title={r.name} onClick={e=>{if(e.metaKey||e.ctrlKey||e.shiftKey)return;e.preventDefault();onNavigate(projectPath(r.name))}}>{r.name}</a><span>{r.count.toLocaleString('en')}</span><i><u style={{width:`${r.count/rows[0].count*100}%`}}/></i></li>)}</ul>
}

// RecentUpdates lists the last index updates. Files are content-addressed, so
// an edited file counts once as added and once as removed, as in a diff.
function RecentUpdates({rows}:{rows:IndexJob[]}){
  const {t,language}=useI18n()
  if(!rows.length)return <p className="chart-empty">{t('No index updates yet.')}</p>
  return <table className="update-table"><tbody>{rows.map(j=>{
    const [,name=j.repository,branch='']=/^(.*) \(([^()]*)\)$/.exec(j.repository)||[]
    const added=j.files_added+j.files_updated,removed=j.files_deleted
    return <tr key={j.id}>
      <td><strong>{name}</strong>{branch&&<small>{branch}</small>}</td>
      <td className="num">{j.status==='failed'?<small className="update-error" title={j.error}>{t('Update failed')}{j.error&&`: ${j.error}`}</small>
        :<span className="file-diff"><ins>+{added.toLocaleString('en')}</ins><del className={removed?'':'none'}>−{removed.toLocaleString('en')}</del>{t('files')}</span>}</td>
      <td className="num"><time>{formatRecent(j.created_at,language)}</time></td>
    </tr>})}</tbody></table>
}

// LatencySection shows the caller's own searches; "Site-wide" widens it to
// everyone's.
function LatencySection({mine}:{mine:Overview}){
  const {t,language}=useI18n()
  const [scope,setScope]=useState<'all'|'me'>('me')
  const data:LatencyProfile=scope==='me'?mine:mine.site||mine
  const rows=(data.latency_hours||[]).map(h=>({time:Date.parse(h.hour),p50:h.p50_ms,p95:h.p95_ms}))
  const dot=(fill:string)=>rows.length<3?{r:3,fill,strokeWidth:0}:false
  return <section><header><h2>{t('Search latency')}</h2><InfoTip text={t('Searches of the last 24 hours, excluding the time spent on first-time indexing.')}/>
      <Segmented value={scope} onChange={setScope} label={t('Latency scope')} options={[['me',t('Mine')],['all',t('Site-wide')]] as const}/></header>
    <div className="usage-chart latency">
      <div className="chart-area">
        {!rows.length?<div className="chart-empty">{scope==='me'?t('No searches of yours in the last 24 hours.'):t('No latency samples yet. Run a search to record one.')}</div>:
        <ResponsiveContainer width="100%" height="100%">
          <ComposedChart data={rows} margin={{top:10,right:chartPx(14),left:0,bottom:0}}>
            <CartesianGrid stroke="currentColor" strokeOpacity={.07} vertical={false}/>
            <XAxis dataKey="time" type="number" scale="time" domain={['dataMin','dataMax']} tickFormatter={(v:number)=>clock(v,language)} minTickGap={48} {...chartXAxis()}/>
            <YAxis tickFormatter={v=>ms(Number(v))} width={chartPx(58)} {...chartAxis}/>
            <Tooltip formatter={(v,name)=>[ms(Number(v)),name]} labelFormatter={(v)=>clock(Number(v),language)} cursor={{stroke:'var(--line-strong)'}} {...chartTooltip}/>
            <Area name="P95" type="linear" dataKey="p95" stroke="var(--c1)" strokeWidth={2} fill="var(--c1)" fillOpacity={.09} dot={dot('var(--c1)')} activeDot={{r:3}} isAnimationActive={false}/>
            <Line name="P50" type="linear" dataKey="p50" stroke="var(--c1-soft)" strokeWidth={2} dot={dot('var(--c1-soft)')} activeDot={{r:3}} isAnimationActive={false}/>
          </ComposedChart>
        </ResponsiveContainer>}
      </div>
      {rows.length>0&&<div className="usage-legend">{[['P95','var(--c1)',data.search_p95_ms],['P50','var(--c1-soft)',data.search_p50_ms]].map(([label,color,value])=><span key={label}><i className="usage-dot" style={{background:String(color)}}/>{label} {ms(Number(value))}</span>)}</div>}
    </div>
  </section>
}
