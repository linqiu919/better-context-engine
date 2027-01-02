import { Loading } from '@geist-ui/core'
import { Clock, RefreshCw, Trash2 } from '../icons'
import { api } from '../api'
import type { AdminProjectDetail, ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { useResource } from '../hooks/useResource'
import { bytes, compact, formatDay, formatFull, formatRecent, money } from '../lib/format'
import { adminApi, isManaged } from '../lib/projects'
import { Button } from './Button'
import { Drawer } from './Drawer'
import { LoadError } from './LoadError'
import { RowStatus } from './ProjectMeta'
import { lastDays, searchesSince } from './SearchHeatmap'

const DAYS=30,LANGUAGES=5
const holder=(p:ProjectRow)=>p.team_id||p.owner_id

// AdminProject shows an administrator what the list cannot: how much a project
// is used, what it holds and how its index was updated. all are the projects
// of the site.
export function AdminProject({project:p,all,refresh,busy,onClose,onSync,onHistory,onDelete}:{project:ProjectRow;all:ProjectRow[];refresh:number;busy:boolean;onClose:()=>void;onSync:()=>void;onHistory:()=>void;onDelete:()=>void}){
  const {t}=useI18n()
  const detail=useResource(()=>api<AdminProjectDetail>(adminApi(p)),[refresh])
  const git=p.git
  return <Drawer title={p.name} status={<RowStatus project={p}/>} onClose={onClose} foot={<>
    <Button auto scale={.7} type="error" ghost icon={<Trash2/>} disabled={busy} onClick={onDelete}>{t('Delete')}</Button>
    {git&&<><Button auto scale={.7} icon={<Clock/>} onClick={onHistory}>{t('Sync history')}</Button>
      <Button auto scale={.7} icon={<RefreshCw/>} disabled={busy||git.status==='syncing'||git.status==='queued'} onClick={onSync}>{t('Sync')}</Button></>}
  </>}>
    {detail.data?<Detail project={p} all={all} {...detail.data}/>:detail.error?<LoadError error={detail.error} onRetry={detail.reload}/>:<div className="files-drawer-state"><Loading/></div>}
  </Drawer>
}

function Detail({project:p,all,searches,model_calls:model,languages,redundant_files,redundant_bytes,patterns,updates}:{project:ProjectRow;all:ProjectRow[]}&AdminProjectDetail){
  const {t,language}=useI18n()
  const git=p.git,owned=all.filter(o=>holder(o)===holder(p)),branches=owned.filter(o=>o.name===p.name).length
  const stored=owned.reduce((n,o)=>n+o.storage_bytes,0),size=languages.reduce((n,l)=>n+l.size_bytes,0)
  const recent=searchesSince(searches,DAYS),before=searchesSince(searches,2*DAYS)-recent,change=before?Math.round((recent-before)/before*100):0
  const counts=new Map(searches.map(r=>[r.day,r.count])),days=lastDays(DAYS),most=Math.max(1,...days.map(d=>counts.get(d)||0))
  const last=[...searches].reverse().find(r=>r.count>0)
  const top=languages.slice(0,LANGUAGES),rest=languages.slice(LANGUAGES)
  const shares=rest.length?[...top,{name:'',file_count:rest.reduce((n,l)=>n+l.file_count,0),size_bytes:rest.reduce((n,l)=>n+l.size_bytes,0)}]:top
  const numbers:[string,string,string][]=[
    [t('Searches'),recent.toLocaleString('en'),before?t('{p} vs previous {n} days',{p:`${change>0?'+':change<0?'−':''}${Math.abs(change)}%`,n:DAYS}):last&&!recent?t('Last on {day}',{day:formatDay(last.day,language)}):''],
    ...model?[
      [t('Tokens used'),model.input_tokens+model.output_tokens?compact(model.input_tokens+model.output_tokens):'—',t('{n} model calls',{n:model.calls.toLocaleString('en')})],
      [t('Cost'),model.cost_usd===undefined?'—':money(model.cost_usd),model.cost_usd===undefined?model.calls?t('Not reported by the services'):'':model.cost_calls<model.calls?t('Reported for {n} calls',{n:model.cost_calls.toLocaleString('en')}):''],
    ] as [string,string,string][]:[],
  ]
  const facts:([string,React.ReactNode]|false|undefined)[]=[
    [t(p.team_id?"Share of the team's storage":"Share of the owner's storage"),stored?`${p.storage_bytes&&p.storage_bytes/stored<.01?'<1':Math.round(p.storage_bytes/stored*100)}% · ${bytes(p.storage_bytes)} / ${bytes(stored)}`:'—'],
    git&&[t('Repository URL'),git.remote_url],
    git&&[t('Automatic sync'),git.sync_interval_min?t('Every {n} minutes',{n:git.sync_interval_min}):t('Off')],
    git&&[t('Last synced'),git.last_sync_at?formatFull(git.last_sync_at,language):t('Not yet')],
    !!p.commit&&[t('Commit'),<code>{p.commit}</code>],
    !git&&!!p.published_at&&[t('Published at'),formatFull(p.published_at,language)],
    !!p.created_at&&[t('Created'),formatFull(p.created_at,language)],
    !!p.id&&[t('Project ID'),<code>{p.id}</code>],
  ]
  return <div className="project-detail">
    <p className="project-of">{[p.owner_username,p.branch].filter(Boolean).join(' · ')}</p>
    <section><h4>{t('Usage, last 30 days')}</h4>
      <div className="project-numbers">{numbers.map(([label,value,note])=><div key={label}><span>{label}</span><strong>{value}</strong><small>{note}</small></div>)}</div>
      {recent>0&&<><div className="rule-days">{days.map(d=><i key={d} className={counts.get(d)?'':'none'} style={{height:`${(counts.get(d)||0)/most*100}%`}} title={`${formatDay(d,language)} · ${counts.get(d)||0}`}/>)}</div>
        <p className="day-range"><span>{formatDay(days[0],language)}</span><span>{t('Today')}</span></p></>}
      {branches>1&&<p className="call-note">{t('Counted for all {n} branches of this project.',{n:branches})}</p>}
    </section>
    {size>0&&<section><h4>{t('Indexed content')}</h4>
      <ul className="project-bars">{shares.map(l=><li key={l.name}><strong>{!l.name||l.name==='Text'?t(l.name?'Other text':'Other languages'):l.name}</strong><span>{t('{n} files, {size}',{n:l.file_count.toLocaleString('en'),size:bytes(l.size_bytes)})}</span><i><u style={{width:`${l.size_bytes/size*100}%`}}/></i></li>)}</ul>
      {redundant_files>0&&<p className="call-note">{t('{n} generated or data files take {size} and probably need no index.',{n:redundant_files.toLocaleString('en'),size:bytes(redundant_bytes)})}{patterns.length>0&&<>{' '}{t('The owner can exclude them:')} <code>{patterns.join('  ')}</code></>}</p>}
    </section>}
    {(!isManaged(p)||git)&&<section><h4>{t('Recent index updates')}</h4>
      {updates.length?<ul className="project-updates">{updates.map((u,i)=><li key={i}><time>{formatRecent(u.at,language)}</time>{u.failed?<span className="update-error" title={u.error}>{t('Update failed')}{u.error&&`: ${u.error}`}</span>
        :<span className="file-diff"><ins>+{u.added.toLocaleString('en')}</ins>{!git&&<del className={u.removed?'':'none'}>−{u.removed.toLocaleString('en')}</del>}{t('files')}</span>}</li>)}</ul>
      :<p className="call-note">{t('No index updates yet.')}</p>}
    </section>}
    <section><h4>{t('Details')}</h4><dl className="project-facts">{facts.map(row=>row&&<div key={row[0]}><dt>{row[0]}</dt><dd>{row[1]}</dd></div>)}</dl></section>
  </div>
}
