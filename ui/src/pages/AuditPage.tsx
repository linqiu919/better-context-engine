import { useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Eye } from '@geist-ui/icons'
import { api } from '../api'
import type { AuditEvent } from '../types'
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

type AuditBatch={events:AuditEvent[];more:boolean}
const loadBatch=(offset:number)=>api<AuditBatch>(`/api/v1/admin/audit-log?offset=${offset}`)
const detailText=(v:unknown)=>typeof v==='string'?v||'—':JSON.stringify(v)

// AuditPage lists audit events, newest first. The server hands them out in
// batches; older ones load on request.
export function AuditPage(){
  const {t,language}=useI18n()
  const list=useResource(()=>loadBatch(0),[])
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
  const target=(e:AuditEvent)=>e.target_id?`${e.target_type} / ${e.target_id}`:e.target_type
  return <>
    <PageHeader title={t('Audit log')} description={t('Immutable record of authentication and privileged actions.')}/>
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Audit log')}>
      <table className="data-table fixed-table card-table audit-table">
        <thead><tr><th>{t('Time')}</th><th>{t('Actor')}</th><th>{t('Action')}</th><th>{t('Target')}</th><th>{t('Result')}</th><th/></tr></thead>
        <tbody ref={body}>{paged.map(event=><tr key={event.id}>
          <td className="c-extra">{formatDate(event.created_at,language)}</td>
          <td className="c-meta" title={event.actor||ip(event)}>{event.actor||<span className="audit-anon">{t('Not signed in')}{ip(event)&&<code>{ip(event)}</code>}</span>}</td>
          <td className="c-main"><code className="inline-code" title={event.action}>{event.action}</code></td>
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
