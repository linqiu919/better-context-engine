import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { Clock } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ConfigRevision, ConfigRevisions, RetrievalSettings } from '../types'
import { useI18n } from '../i18n'
import { Panel } from '../components/Panel'
import { LoadError } from '../components/LoadError'
import { Pagination } from '../components/Pagination'
import { usePaged } from '../hooks/usePaged'
import { useResource } from '../hooks/useResource'
import { formatDate } from '../lib/format'

const BASE='/api/v1/admin/settings/retrieval'
type Label=(name:string)=>string
type Decision={kind:'approve'|'reject'|'restore';revision:ConfigRevision}

// ConfigRevisionsPanel lists the retrieval configuration's history and lets an
// administrator confirm or reject what agents proposed, restore an earlier
// configuration and mark the one a full reset returns to. `version` changes
// whenever the form saves, which reloads the list; onPending reports the
// proposals still waiting. `label` names a configuration field in prose. Rows
// keep one height: a change is summarized on one line and opens in full.
export function ConfigRevisionsPanel({version,label,onApplied,onPending}:{version:string;label:Label;onApplied:(settings:RetrievalSettings)=>void;onPending:(pending:ConfigRevision[])=>void}){
  const {t,language}=useI18n()
  const loaded=useResource(()=>api<ConfigRevisions>(`${BASE}/revisions`),[version])
  const [decision,setDecision]=useState<Decision|null>(null)
  const [viewing,setViewing]=useState<ConfigRevision|null>(null)
  const [marking,setMarking]=useState(false)
  const [error,setError]=useState('')
  const data=loaded.data
  const {paged,...paging}=usePaged(data?.history||[])
  useEffect(()=>onPending(data?.pending||[]),[data,onPending])
  const markStable=async()=>{
    setMarking(true);setError('')
    try{await api(`${BASE}/stable`,{method:'POST',...jsonBody({})});loaded.reload()}
    catch(e){setError(t((e as Error).message))}
    finally{setMarking(false)}
  }
  const source=(r:ConfigRevision)=>r.source==='agent'?`${t('Agent')} · ${r.token_name||r.actor}`:r.source==='baseline'?t('System'):r.actor||t('Console')
  // The stable configuration is in effect when its row has nothing to restore.
  const stableNow=!!data?.stable&&data.history.some(r=>r.id===data.stable&&!r.restorable)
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
        <ChangeSummary revision={r} label={label} onOpen={()=>setDecision({kind:'approve',revision:r})}/>
        <div className="row-actions">
          <Button auto scale={.62} onClick={()=>setDecision({kind:'reject',revision:r})}>{t('Reject')}</Button>
          <Button auto scale={.62} type="secondary" onClick={()=>setDecision({kind:'approve',revision:r})}>{t('Review and confirm')}</Button>
        </div>
      </div>)}
      {!data.history.length?<p className="panel-note">{t('No changes recorded yet.')}</p>
      :<div className={`data-table-wrap config-history${paging.total>paging.size?' paged':''}`} role="region" tabIndex={0} aria-label={t('Configuration history')}>
        <table className="data-table config-table">
          <thead><tr><th>{t('ID')}</th><th>{t('Time')}</th><th>{t('Changed by')}</th><th>{t('Changes')}</th><th/></tr></thead>
          <tbody>{paged.map(r=><tr key={r.id}>
            <td><code>#{r.id}</code></td>
            <td>{formatDate(r.applied_at||r.created_at,language)}</td>
            <td title={source(r)}>{source(r)}</td>
            <td><div className="config-cell">
              <ChangeSummary revision={r} label={label} onOpen={()=>setViewing(r)}/>
              {r.id===data.stable&&<span className="scope-pill ingest">{t('Stable')}</span>}
              {r.status==='rejected'&&<span className="scope-pill">{t('Rejected')}</span>}
            </div></td>
            <td><div className="text-actions">
              {r.restorable&&<button type="button" className="text-link" onClick={()=>setDecision({kind:'restore',revision:r})}>{t('Restore')}</button>}
              {fieldsOf(r).length>0&&<button type="button" className="text-link" onClick={()=>setViewing(r)}>{t('View')}</button>}
            </div></td>
          </tr>)}</tbody>
        </table>
      </div>}
      <Pagination total={paging.total} page={paging.page} size={paging.size} onChange={paging.setPage}/>
    </>}
    {viewing&&<DetailModal revision={viewing} label={label} source={source(viewing)} stable={viewing.id===data?.stable} onClose={()=>setViewing(null)} onRestore={()=>{setDecision({kind:'restore',revision:viewing});setViewing(null)}}/>}
    {decision&&<DecisionModal decision={decision} label={label} onClose={()=>setDecision(null)} onDone={settings=>{
      setDecision(null)
      if(settings)onApplied(settings)
      loaded.reload()
    }}/>}
  </Panel>
}

const fieldsOf=(r:ConfigRevision)=>[...Object.keys(r.changes||{}).sort((a,b)=>a.localeCompare(b)),...(r.keys_changed||[])]

function useValue(){
  const {t}=useI18n()
  return (v:string)=>v===''?t('(empty)'):v==='true'||v==='on'?t('Enabled'):v==='false'||v==='off'?t('Off'):v
}

// ChangeSummary puts a change on one line: a single field with its values,
// several by name. What does not fit is cut off and opens with the rest.
function ChangeSummary({revision,label,onOpen}:{revision:ConfigRevision;label:Label;onOpen:()=>void}){
  const {t,language}=useI18n()
  const value=useValue()
  const fields=fieldsOf(revision)
  if(!fields.length)return <span className="config-summary muted">{t(revision.source==='baseline'?'Recorded state':'No setting changed')}</span>
  const only=fields.length===1?revision.changes?.[fields[0]]:undefined
  const names=fields.map(label).join(language==='zh'?'、':', ')
  return <button type="button" className="config-summary" title={t('View change details')} onClick={onOpen}>
    <span>{revision.action==='restore'&&revision.reason&&`${t('Restored {id}',{id:revision.reason})} · `}{names}{only?<em>{value(only.from)} → {value(only.to)}</em>:fields.length===1&&<em>{t('replaced')}</em>}</span>
    {fields.length>1&&<small>{t('{n} settings',{n:fields.length})}</small>}
  </button>
}

function ChangeTable({revision,label}:{revision:ConfigRevision;label:Label}){
  const {t}=useI18n()
  const value=useValue()
  return <div className="config-diff" role="region" tabIndex={0} aria-label={t('Changes')}><table>
    <thead><tr><th>{t('Setting')}</th><th>{t('Before')}</th><th>{t('After')}</th></tr></thead>
    <tbody>{fieldsOf(revision).map(name=>{
      const c=revision.changes?.[name]
      return <tr key={name}><th scope="row">{label(name)}<code>{name}</code></th>{c?<><td>{value(c.from)}</td><td>{value(c.to)}</td></>:<><td>••••••</td><td>{t('replaced')}</td></>}</tr>
    })}</tbody>
  </table></div>
}

function DetailModal({revision,label,source,stable,onClose,onRestore}:{revision:ConfigRevision;label:Label;source:string;stable:boolean;onClose:()=>void;onRestore:()=>void}){
  const {t,language}=useI18n()
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card config-decision wide" role="dialog" aria-modal="true" aria-label={t('Change details')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Change details')} <code>#{revision.id}</code>{stable&&<span className="scope-pill ingest">{t('Stable')}</span>}{revision.status==='rejected'&&<span className="scope-pill">{t('Rejected')}</span>}</h3>
    <p className="modal-text">{formatDate(revision.applied_at||revision.created_at,language)} · {source}{revision.decided_by&&revision.source==='agent'&&` · ${t(revision.status==='rejected'?'Rejected by {name}':'Confirmed by {name}',{name:revision.decided_by})}`}</p>
    {revision.reason&&<p className="config-reason">{revision.action==='restore'?t('Restored {id}',{id:revision.reason}):revision.reason}</p>}
    <ChangeTable revision={revision} label={label}/>
    <div className="modal-actions">{revision.restorable&&<Button auto scale={.8} onClick={onRestore}>{t('Restore this configuration')}</Button>}<Button auto scale={.8} type="secondary" onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
}

const KEY_LABEL:Record<string,string>={embedding_api_key:'Embedding API key',reranker_api_key:'Reranker API key',enhancer_api_key:'Enhancer API key'}

// DecisionModal confirms one decision. When a service moves to another address
// its key has to be typed again: the server never sends a stored key to an
// address it was not entered for.
function DecisionModal({decision,label,onClose,onDone}:{decision:Decision;label:Label;onClose:()=>void;onDone:(settings?:RetrievalSettings)=>void}){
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
  return <div className="modal-backdrop" onClick={cancel}><form className={`modal-card config-decision${kind==='restore'?'':' wide'}`} role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{title}</h3>
    <p className="modal-target">#{revision.id}{revision.reason&&kind!=='restore'?` · ${revision.reason}`:''}</p>
    {kind!=='restore'&&<ChangeTable revision={revision} label={label}/>}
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
