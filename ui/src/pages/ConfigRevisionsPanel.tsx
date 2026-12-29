import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { Clock } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ConfigRevision, ConfigRevisions, RetrievalSettings } from '../types'
import { useI18n } from '../i18n'
import { Panel } from '../components/Panel'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'
import { formatDate } from '../lib/format'

const BASE='/api/v1/admin/settings/retrieval'
const PAGE=8
type Decision={kind:'approve'|'reject'|'restore';revision:ConfigRevision}

// ConfigRevisionsPanel lists the retrieval configuration's history and lets an
// administrator confirm or reject what agents proposed, restore an earlier
// configuration and mark the one a full reset returns to. `version` changes
// whenever the form saves, which reloads the list; onPending reports the
// proposals still waiting.
export function ConfigRevisionsPanel({version,onApplied,onPending}:{version:string;onApplied:(settings:RetrievalSettings)=>void;onPending:(pending:ConfigRevision[])=>void}){
  const {t,language}=useI18n()
  const loaded=useResource(()=>api<ConfigRevisions>(`${BASE}/revisions`),[version])
  const [decision,setDecision]=useState<Decision|null>(null)
  const [showAll,setShowAll]=useState(false)
  const [marking,setMarking]=useState(false)
  const [error,setError]=useState('')
  const data=loaded.data
  useEffect(()=>onPending(data?.pending||[]),[data,onPending])
  const markStable=async()=>{
    setMarking(true);setError('')
    try{await api(`${BASE}/stable`,{method:'POST',...jsonBody({})});loaded.reload()}
    catch(e){setError(t((e as Error).message))}
    finally{setMarking(false)}
  }
  const source=(r:ConfigRevision)=>r.source==='agent'?`${t('Agent')} · ${r.token_name||r.actor}`:r.source==='baseline'?t('Recorded state'):r.actor||t('Console')
  // The stable configuration is in effect when its row has nothing to restore.
  const stableNow=!!data?.stable&&data.history.some(r=>r.id===data.stable&&!r.restorable)
  const rows=data?(showAll?data.history:data.history.slice(0,PAGE)):[]
  return <Panel title={t('Configuration history')} icon={Clock} sub={t('Records every change to the retrieval configuration. A full reset by an agent returns to the stable version.')} flush actions={<Button auto scale={.7} loading={marking} disabled={!data||stableNow} onClick={()=>void markStable()}>{t(stableNow?'Current configuration is stable':'Mark current as stable')}</Button>}>
    {error&&<p className="form-error panel-note">{error}</p>}
    {loaded.error&&<div className="panel-note"><LoadError error={loaded.error} onRetry={loaded.reload}/></div>}
    {!data?!loaded.error&&<div className="panel-note"><Loading/></div>:<>
      {data.pending.map(r=><div key={r.id} className="config-pending">
        <div className="config-pending-head">
          <span className="status-pill warn"><i className="status-dot warn"/><em>{t('Waiting for confirmation')}</em></span>
          <small>#{r.id} · {source(r)} · {formatDate(r.created_at,language)}</small>
        </div>
        {r.reason&&<p>{r.reason}</p>}
        <ChangeList revision={r}/>
        <div className="row-actions">
          <Button auto scale={.62} onClick={()=>setDecision({kind:'reject',revision:r})}>{t('Reject')}</Button>
          <Button auto scale={.62} type="secondary" onClick={()=>setDecision({kind:'approve',revision:r})}>{t('Review and confirm')}</Button>
        </div>
      </div>)}
      {!data.history.length?<p className="panel-note">{t('No changes recorded yet.')}</p>
      :<div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Configuration history')}>
        <table className="data-table config-table">
          <thead><tr><th>{t('Time')}</th><th>{t('Changed by')}</th><th>{t('Changes')}</th><th/></tr></thead>
          <tbody>{rows.map(r=><tr key={r.id}>
            <td>{formatDate(r.applied_at||r.created_at,language)}<small className="token-created">#{r.id}</small></td>
            <td>{source(r)}{r.decided_by&&r.source==='agent'&&<small className="token-created">{t(r.status==='rejected'?'Rejected by {name}':'Confirmed by {name}',{name:r.decided_by})}</small>}</td>
            <td>
              {r.id===data.stable&&<span className="scope-pill ingest">{t('Stable')}</span>}
              {r.status==='rejected'&&<span className="scope-pill">{t('Rejected')}</span>}
              <ChangeList revision={r}/>
              {r.reason&&<small className="token-created">{r.action==='restore'?t('Restored {id}',{id:r.reason}):r.reason}</small>}
            </td>
            <td><div className="row-actions">{r.restorable&&<Button auto scale={.62} onClick={()=>setDecision({kind:'restore',revision:r})}>{t('Restore')}</Button>}</div></td>
          </tr>)}</tbody>
        </table>
      </div>}
      {!showAll&&data.history.length>PAGE&&<div className="panel-foot"><Button auto scale={.7} onClick={()=>setShowAll(true)}>{t('Show all')}</Button></div>}
    </>}
    {decision&&<DecisionModal decision={decision} onClose={()=>setDecision(null)} onDone={settings=>{
      setDecision(null)
      if(settings)onApplied(settings)
      loaded.reload()
    }}/>}
  </Panel>
}

function ChangeList({revision}:{revision:ConfigRevision}){
  const {t}=useI18n()
  const changes=Object.entries(revision.changes||{}).sort(([a],[b])=>a.localeCompare(b))
  const value=(v:string)=>v===''?t('(empty)'):v
  return <ul className="config-changes">
    {changes.map(([name,c])=><li key={name}><code>{name}</code><span>{value(c.from)} → {value(c.to)}</span></li>)}
    {(revision.keys_changed||[]).map(name=><li key={name}><code>{name}</code><span>{t('replaced')}</span></li>)}
  </ul>
}

const KEY_LABEL:Record<string,string>={embedding_api_key:'Embedding API key',reranker_api_key:'Reranker API key',enhancer_api_key:'Enhancer API key'}

// DecisionModal confirms one decision. When a service moves to another address
// its key has to be typed again: the server never sends a stored key to an
// address it was not entered for.
function DecisionModal({decision,onClose,onDone}:{decision:Decision;onClose:()=>void;onDone:(settings?:RetrievalSettings)=>void}){
  const {t}=useI18n()
  const {kind,revision}=decision
  const [keys,setKeys]=useState<Record<string,string>>({})
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const needed=kind==='reject'?[]:revision.keys_needed||[]
  const title=t(kind==='approve'?'Confirm configuration change':kind==='reject'?'Reject configuration change':'Restore configuration')
  const reembeds=kind==='approve'&&['embedding_model','embedding_dimensions'].some(name=>revision.changes?.[name])
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy)return
    setBusy(true);setError('')
    try{
      const v=await api<{settings?:RetrievalSettings}>(`${BASE}/revisions/${revision.id}/${kind}`,{method:'POST',...jsonBody(kind==='reject'?{}:{keys})})
      onDone(v.settings)
    }catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card config-decision" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{title}</h3>
    <p className="modal-target">#{revision.id}{revision.reason&&kind!=='restore'?` · ${revision.reason}`:''}</p>
    {kind!=='restore'&&<ChangeList revision={revision}/>}
    <p className="modal-text">{t(kind==='approve'?'The affected models are tested first; if a test fails, nothing changes.'
      :kind==='reject'?'The proposal is closed and nothing changes.'
      :'Returns every setting to its value after this change. The affected models are tested first; if a test fails, nothing changes. A different embedding model or width re-embeds every project.')}</p>
    {reembeds&&<p className="form-error">{t('This changes the embedding model or width: every project is embedded again, which takes time and costs API usage.')}</p>}
    {needed.length>0&&<div className="modal-form">
      {needed.map(name=><label key={name} className="modal-field">
        <span>{t(KEY_LABEL[name]||name)}</span>
        <input type="password" autoComplete="new-password" required value={keys[name]||''} onChange={e=>setKeys(cur=>({...cur,[name]:e.target.value}))}/>
      </label>)}
      <p className="modal-hint">{t('The service address changes, so its key must be entered again. For a service without keys, enter any text.')}</p>
    </div>}
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type={kind==='reject'?'error':'secondary'} htmlType="submit" loading={busy}>{t(kind==='approve'?'Confirm and apply':kind==='reject'?'Reject':'Restore')}</Button></div>
  </form></div>
}
