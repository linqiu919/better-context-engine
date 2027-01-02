import { useEffect, useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { Chip, Download, Search } from '../icons'
import { api, jsonBody } from '../api'
import type { AuthState } from '../nav'
import type { ModelCall, ModelCallContent, ModelCallDetail, ModelCallTotals, ModelLogSettings, User } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { Drawer } from '../components/Drawer'
import { Empty } from '../components/Empty'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { Pagination } from '../components/Pagination'
import { RowMenu } from '../components/RowMenu'
import { Status } from '../components/Status'
import { useFitRows } from '../hooks/useFitRows'
import { usePaged } from '../hooks/usePaged'
import { useResource, waiting } from '../hooks/useResource'
import { compact, formatFull, formatRecent, money, ms } from '../lib/format'
import { ModelLogModal, SETTINGS_PATH } from './ModelLogModal'
import { Select } from '../components/Select'

const PURPOSES:Record<string,string>={
  query_embedding:'Embed the question',code_embedding:'Embed code',rerank:'Rerank results',expand:'Expand search terms',
  decompose:'Split the question',summary:'Summarize code',enhance:'Enhance prompt',model_test:'Test model',
  rule_match:'Match rules to the task',rule_import:'Split a document into rules',memory_match:'Match memories to the task',memory_organize:'Organize memories',
}
const KINDS=[['','All types'],['embedding','Embedding model'],['rerank','Reranker model'],['llm','Language model']] as const
const RESULTS=[['','All results'],['failed','Not successful'],['rate_limited','rate_limited'],['timeout','timeout']] as const
const RANGES=[['1','Last hour'],['24','Last 24 hours'],['168','Last 7 days'],['720','Last 30 days'],['','All time']] as const

type Filter={q:string;kind:string;status:string;hours:string}
type Batch={filter:string;calls:ModelCall[];next:string;totals:ModelCallTotals|null}
const START:Filter={q:'',kind:'',status:'',hours:'24'}
const filterQuery=({q,kind,status,hours}:Filter)=>new URLSearchParams(Object.entries({q,kind,status,since:hours&&new Date(Date.now()-Number(hours)*3600000).toISOString()}).filter(([,v])=>v)).toString()

// ModelCallsPage lists the requests BCE sent to models, newest first: every
// call for administrators, otherwise (mine) those of the signed-in account.
export function ModelCallsPage({mine,onAccount}:{mine?:boolean;onAccount?:(change:Partial<AuthState>)=>void}){
  const {t,language}=useI18n()
  const path=mine?'/api/v1/me/model-calls':'/api/v1/admin/model-calls'
  const [filter,setFilter]=useState(START)
  const [search,setSearch]=useState('')
  const [viewing,setViewing]=useState<ModelCall|null>(null)
  const [more,setMore]=useState(false)
  const change=(next:Partial<Filter>)=>setFilter(cur=>({...cur,...next}))
  useEffect(()=>{const q=search.trim();if(q===filter.q)return;const timer=window.setTimeout(()=>change({q}),300);return()=>window.clearTimeout(timer)},[search,filter.q])

  const list=useResource<Batch>(()=>{const query=filterQuery(filter);return api<Omit<Batch,'filter'>>(`${path}?${query}`).then(v=>({...v,filter:query}))},[path,filter])
  const settings=useResource(()=>mine?Promise.resolve(null):api<ModelLogSettings>(SETTINGS_PATH),[mine])
  const calls=list.data?.calls
  // Page size follows the viewport height so the table fills the pane without a scrollbar.
  const body=useRef<HTMLTableSectionElement>(null)
  const log=settings.data
  const undecided=!!log&&!log.content_decided,missing=log?.missing||0
  const loading=waiting(list,settings)
  const fit=useFitRows(body,`${loading} ${calls?.length} ${undecided} ${missing>0}`)
  const {page,setPage,paged,total,size}=usePaged(calls||[],fit)
  useEffect(()=>setPage(1),[filter])
  const loadOlder=async()=>{
    if(more||!list.data)return
    const {filter:query,next}=list.data
    setMore(true)
    try{
      const older=await api<Omit<Batch,'filter'>>(`${path}?${query}&cursor=${encodeURIComponent(next)}`)
      // The filter may have changed in the meantime.
      list.setData(cur=>cur&&cur.filter===query?{...cur,next:older.next,calls:[...cur.calls,...older.calls]}:cur)
    }catch(e){toast.error(e)}
    finally{setMore(false)}
  }

  const [editing,setEditing]=useState<User[]|null>(null)
  const [busy,setBusy]=useState(false)
  const act=async(run:()=>Promise<void>)=>{
    if(busy)return
    setBusy(true)
    try{await run()}catch(e){toast.error(e)}finally{setBusy(false)}
  }
  const patch=async(change:object)=>settings.setData(await api<ModelLogSettings>(SETTINGS_PATH,{method:'PATCH',...jsonBody(change)}))
  const openSettings=()=>act(async()=>{
    const [users,current]=await Promise.all([api<{users:User[]}>('/api/v1/admin/users'),api<ModelLogSettings>(SETTINGS_PATH)])
    settings.setData(current);setEditing(users.users.filter(u=>u.role==='admin'))
  })
  const clearMissing=()=>act(async()=>{await patch({clear_missing:true});onAccount?.({model_calls_missing:undefined})})
  const download=(format:string)=>{
    const a=document.createElement('a')
    a.href=`${path}/export?format=${format}&${filterQuery(filter)}`;a.download='';a.click()
  }

  if(loading)return <Loading/>
  if(!calls)return <LoadError error={list.error} onRetry={list.reload}/>
  const select=(name:'kind'|'status'|'hours',label:string,options:readonly (readonly [string,string])[])=>
    <Select label={t(label)} value={filter[name]} options={options.map(([v,text])=>[v,t(text)])} onChange={v=>change({[name]:v})}/>
  const totals=list.data?.totals
  const find=t(mine?'Project or ID':'User, project or ID')
  return <>
    <PageHeader title={t('Model calls')} actions={<>
      <label className="table-search compact"><Search size={13}/><input type="search" value={search} onChange={e=>setSearch(e.target.value)} placeholder={find} aria-label={find}/></label>
      {select('kind','Type',KINDS)}{select('status','Result',RESULTS)}{select('hours','Time',RANGES)}
      {!mine&&<><RowMenu label={t('Export')} scale={.7} items={['CSV','JSON'].map(f=>({label:f,icon:<Download/>,onAction:()=>download(f.toLowerCase())}))}/>
      <Button auto scale={.7} disabled={busy} onClick={()=>void openSettings()}>{t('Log settings')}</Button></>}
    </>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {settings.error&&<LoadError error={settings.error} onRetry={settings.reload}/>}
    {log&&missing>0&&<div className="idle-bar"><i className="status-dot warn"/>
      <p><strong>{t('{n} model calls are missing from this log.',{n:missing})}</strong> {t('The database could not store them, last at {time}. The calls themselves were not affected.',{time:formatFull(log.missing_at,language)})}</p>
      <div><Button auto scale={.7} disabled={busy} onClick={()=>void clearMissing()}>{t('Got it')}</Button></div>
    </div>}
    {undecided&&<div className="idle-bar"><i className="status-dot warn"/>
      <p><strong>{t('Should requests and answers be stored for review?')}</strong> {t('Until you decide, only the basic record of each call is kept.')}</p>
      <div><button type="button" className="text-link" disabled={busy} onClick={()=>void act(()=>patch({content:false}))}>{t('Keep basic records only')}</button>
        <Button auto scale={.7} disabled={busy} onClick={()=>void openSettings()}>{t('Choose')}</Button></div>
    </div>}
    {totals&&totals.calls>0&&<Totals {...totals}/>}
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Model calls')}>
      <table className={`data-table fixed-table card-table calls-table${mine?' mine':''}`}>
        <thead><tr><th className="w-time">{t('Time')}</th><th>{t('Purpose')}</th><th className="w-model wide-only">{t('Model')}</th>{!mine&&<th className="w-user">{t('User')}</th>}<th className="w-project">{t('Project')}</th><th className="w-tokens num">{t('Input tokens')}</th><th className="w-tokens num">{t('Output tokens')}</th><th className="w-cost num">{t('Cost')}</th><th className="w-time-taken num">{t('Duration')}</th></tr></thead>
        <tbody ref={body}>{paged.map(call=><tr key={call.id} onClick={()=>setViewing(call)}>
          <td className="c-act">{formatRecent(call.created_at,language)}</td>
          <td className="c-main"><button type="button" className="row-open">{t(PURPOSES[call.purpose]||call.purpose)}</button>{call.status!=='ok'&&<span className={`call-issue${call.status==='failed'?' bad':call.status==='canceled'?' muted':''}`}>{[call.http_status,t(call.status)].filter(Boolean).join(' ')}</span>}</td>
          <td className="wide-only" title={call.model}>{call.model}</td>
          {!mine&&<td className="c-meta" title={call.username}>{call.username||<span className="muted">{t('Background task')}</span>}</td>}
          <td className={mine?'c-meta':undefined} title={call.project}>{call.project||'—'}</td>
          <td className="num">{count(call.input_tokens)}</td>
          <td className="num">{count(call.output_tokens)}</td>
          <td className="num">{call.cost_usd===undefined?'—':money(call.cost_usd)}</td>
          <td className="num c-side">{ms(call.duration_ms)}</td>
        </tr>)}</tbody>
      </table>
      {!calls.length&&<Empty icon={Chip} title={t('No model calls')} text={t(filter.q||filter.kind||filter.status||filter.hours?'Nothing matches. Try a longer period or fewer filters.':'Requests to embedding, reranker and language models are listed here.')}/>}
    </div>
    <Pagination total={total} page={page} onChange={setPage} size={size} extra={list.data?.next&&<button type="button" className="text-link strong" disabled={more} onClick={()=>void loadOlder()}>{t(more?'Loading…':'Load older records')}</button>}/>
    {viewing&&<CallDrawer call={viewing} mine={mine} onClose={()=>setViewing(null)} onOperation={id=>{setViewing(null);setSearch(id);setFilter({...START,q:id,hours:''})}}/>}
    {editing&&log&&<ModelLogModal settings={log} admins={editing} onClose={()=>setEditing(null)} onSaved={next=>{settings.setData(next);setEditing(null)}}/>}
  </>
}

// count is a number of tokens; a service that reports none gets a dash.
const count=(n:number)=>n?n.toLocaleString('en'):'—'

// Totals adds up every call the filter selects, not only the loaded ones, as far
// as the services reported them.
function Totals({calls,input_tokens,output_tokens,reasoning_tokens,cached_tokens,cost_calls,cost_usd}:ModelCallTotals){
  const {t}=useI18n()
  const sum=(n:number)=>n?compact(n):'—'
  const items:[string,string,string,string?][]=[
    [t('Calls'),calls.toLocaleString('en'),''],
    [t('Input tokens'),sum(input_tokens),cached_tokens?t('{n} from the cache',{n:compact(cached_tokens)}):'',count(input_tokens)],
    [t('Output tokens'),sum(output_tokens),reasoning_tokens?t('{n} for thinking',{n:compact(reasoning_tokens)}):'',count(output_tokens)],
    [t('Cost'),cost_usd===undefined?'—':money(cost_usd),cost_usd===undefined?t('Not reported by the services'):cost_calls<calls?t('Reported for {n} calls',{n:cost_calls.toLocaleString('en')}):''],
  ]
  return <div className="kpi-row calls-totals">{items.map(([label,value,note,full])=><div key={label} className="kpi"><span>{label}</span><strong title={full}>{value}</strong><small>{note}</small></div>)}</div>
}

function CallDrawer({call,mine,onClose,onOperation}:{call:ModelCall;mine?:boolean;onClose:()=>void;onOperation:(id:string)=>void}){
  const {t,language}=useI18n()
  const path=`/api/v1/admin/model-calls/${encodeURIComponent(call.id)}`
  const detail=useResource(()=>mine?Promise.resolve(null):api<ModelCallDetail>(path),[path,mine])
  const [shown,setShown]=useState<{content:ModelCallContent;until:string}|null>(null)
  const [busy,setBusy]=useState(false)
  const view=async()=>{
    setBusy(true)
    try{setShown(await api(`${path}/content`))}catch(e){toast.error(e)}finally{setBusy(false)}
  }
  const more=detail.data,ready=mine||!!more
  const missing=t('Not reported by the service')
  const tokens=(n:number,part:number|undefined,text:string)=>n?`${count(n)}${part?` · ${t(text,{n:count(part)})}`:''}`:missing
  const rows:[string,React.ReactNode][]=[
    [t('Time'),formatFull(call.created_at,language)],
    [t('Model'),call.model],
    ...(call.host?[[t('Service host'),call.host]] as [string,string][]:[]),
    ...(mine?[]:[[t('User'),call.username||t('Background task')]] as [string,string][]),
    ...(call.shared_with?.length?[[t('Also answered'),call.shared_with.join(', ')]] as [string,string][]:[]),
    [t('Project'),call.project||'—'],
    [t('Input tokens'),tokens(call.input_tokens,call.cached_tokens,'{n} from the cache')],
    ...(call.kind==='llm'?[[t('Output tokens'),tokens(call.output_tokens,call.reasoning_tokens,'{n} for thinking')]] as [string,string][]:[]),
    [t('Cost'),call.cost_usd===undefined?missing:money(call.cost_usd)],
    ...(call.kind==='llm'?[]:[[t('Texts sent'),`${call.items.toLocaleString('en')}${call.dimensions?` · ${t('{n} dimensions',{n:call.dimensions})}`:''}`]] as [string,string][]),
    [t('Duration'),ms(call.duration_ms)],
    ...(call.attempt>1?[[t('Attempt'),call.attempt]] as [string,number][]:[]),
    ...(call.error?[[t('Reason'),call.error]] as [string,string][]:[]),
    ...(more&&more.operation_calls>1?[[t('Same operation'),<button type="button" className="text-link strong" onClick={()=>onOperation(call.operation_id)}>{t('{n} calls',{n:more.operation_calls})}</button>]] as [string,React.ReactNode][]:[]),
    ['ID',<code>{call.id}</code>],
  ]
  return <Drawer title={t(PURPOSES[call.purpose]||call.purpose)} status={<Status value={call.status==='ok'?'success':call.status}/>} onClose={onClose}>
    {detail.error?<LoadError error={detail.error} onRetry={detail.reload}/>:!ready?<div className="files-drawer-state"><Loading/></div>:<div className="call-detail">
      <dl className="detail-list">{rows.map(([name,value])=><div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}</dl>
      {more&&(shown?<CallContent {...shown}/>
        :!more.call.has_content?<p className="call-note">{t('No request or answer was stored for this call.')}</p>
        :!more.can_view_content?<p className="call-note">{t('The request and answer are stored, but you are not among the administrators who may view them. The list is in the log settings.')}</p>
        :<div className="call-reveal"><p className="call-note">{t('Viewing the request and answer is recorded in the activity log.')}</p><Button auto scale={.7} loading={busy} onClick={()=>void view()}>{t('View content')}</Button></div>)}
    </div>}
  </Drawer>
}

function CallContent({content,until}:{content:ModelCallContent;until:string}){
  const {t,language}=useI18n()
  const [raw,setRaw]=useState(false)
  const box=(title:string,text:string)=><section><h4>{title}</h4>{text
    ?<div className="call-box" tabIndex={0}>{(raw?[{label:'',text}]:readable(text,t)).map((part,i)=><div key={i}>{part.label&&<small>{part.label}</small>}<pre>{part.text}</pre></div>)}</div>
    :<p className="call-note">{t('Nothing was returned.')}</p>}</section>
  const notes=[
    content.code?.length&&t('{n} pieces of code were sent.',{n:content.code.length}),
    content.redacted>0&&t('{n} suspected secrets were hidden.',{n:content.redacted}),
    content.truncated&&t('The text was too long and is cut off.'),
  ].filter(Boolean)
  return <>
    {box(t('Request content'),content.request)}
    {box(t('Answer content'),content.response)}
    <p className="call-note">{notes.map(n=><span key={String(n)}>{n} </span>)}{t('Kept until {date}. This view has been added to the activity log.',{date:formatFull(until,language)})} <button type="button" className="text-link strong" onClick={()=>setRaw(v=>!v)}>{t(raw?'Show as text':'Show as sent')}</button></p>
  </>
}

const asText=(v:unknown)=>typeof v==='string'?v:JSON.stringify(v,null,2)
// readable takes the texts out of the JSON a model service receives or returns.
function readable(raw:string,t:(key:string,values?:Record<string,string|number>)=>string):{label:string;text:string}[]{
  let v:Record<string,unknown>
  try{v=JSON.parse(raw)}catch{return [{label:'',text:raw}]}
  if(typeof v!=='object'||!v)return [{label:'',text:raw}]
  if(Array.isArray(v.messages))return v.messages.map(m=>({label:String(m?.role||''),text:asText(m?.content??m)}))
  if(Array.isArray(v.choices)&&v.choices.every(c=>typeof c?.message?.content==='string'))return v.choices.map(c=>({label:'',text:c.message.content}))
  if(Array.isArray(v.documents))return [{label:t('Question'),text:asText(v.query)},{label:t('Results to rank'),text:v.documents.map(asText).join('\n\n')}]
  if(v.input!==undefined)return [{label:'',text:Array.isArray(v.input)?v.input.map(asText).join('\n\n'):asText(v.input)}]
  if(typeof v.vectors==='number')return [{label:'',text:t('{n} vectors with {d} dimensions; the values are not stored.',{n:v.vectors,d:Number(v.dimensions)})}]
  return [{label:'',text:asText(v)}]
}
