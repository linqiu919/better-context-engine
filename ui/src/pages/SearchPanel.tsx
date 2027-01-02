import { useEffect, useRef, useState } from 'react'
import { Search } from '../icons'
import { Loading } from '@geist-ui/core'
import { Select } from '../components/Select'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { ProjectRow, SearchResponse } from '../types'
import { useI18n } from '../i18n'
import { Empty } from '../components/Empty'
import { Score } from '../components/Score'
import { compact, ms } from '../lib/format'
import { useGlide } from '../hooks/useGlide'
import { indexState } from '../lib/indexState'
import { isManaged, rowKey } from '../lib/projects'

// SearchPanel runs a retrieval against one branch of a project and shows why
// each fragment was selected (BCE response + ranked hits).
export function SearchPanel({projects}:{projects:ProjectRow[]}){
  const {t}=useI18n()
  const [selectedKey,setSelectedKey]=useState(''),[query,setQuery]=useState('')
  const [result,setResult]=useState<SearchResponse|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('')
  const runSeq=useRef(0)
  useEffect(()=>()=>{runSeq.current++},[])
  const isReady=(p:ProjectRow)=>indexState(p).kind==='ready'
  // Cloud projects carry a source suffix so branches of the same name stay
  // apart; an index that is not ready says how far it is.
  const optionLabel=(p:ProjectRow)=>{const s=indexState(p),name=(p.branch||t('Default'))+(isManaged(p)?(p.git?' · Git':' · Push'):'');return s.kind==='ready'?name:s.kind==='indexing'?`${name} · ${t('Indexing')} ${s.pct}%`:`${name} · —`}
  // Until one is picked, the first searchable branch is selected.
  const selected=projects.find(p=>rowKey(p)===selectedKey)||projects.find(isReady)
  const snapshotID=selected?.snapshot_id||''
  const run=async()=>{
    if(busy||!snapshotID||!query.trim())return
    const id=++runSeq.current
    // A failed run clears the previous result so its fragments are never
    // shown under the new query's error.
    setBusy(true);setError('')
    try{
      const res=await api<SearchResponse>('/api/v1/search/inspect',{method:'POST',...jsonBody({snapshot_id:snapshotID,query,max_output_length:0})})
      if(id===runSeq.current)setResult(res)
    }catch(e){
      if(id===runSeq.current){setError((e as Error).message);setResult(null)}
    }finally{
      if(id===runSeq.current)setBusy(false)
    }
  }
  return <div className="search-workbench">
    <section className="query-panel">
      <label>{t('Branch')}</label>
      <Select field label={t('Branch')} value={selected?rowKey(selected):''} disabled={!selected} placeholder={t('Projects are being indexed; try again shortly.')} options={projects.map(p=>[rowKey(p),optionLabel(p),!isReady(p)])} onChange={setSelectedKey}/>
      <label>{t('Information request')}</label>
      <textarea value={query} onChange={e=>setQuery(e.target.value)} rows={7} placeholder={t('e.g. Where is authentication implemented?')}/>
      <div className="query-actions"><Button auto type="secondary" loading={busy} disabled={!snapshotID||!query.trim()} onClick={run}>{t('Run retrieval')}</Button></div>
      {error&&<p className="form-error">{t(error)}</p>}
    </section>
    <section className="result-panel">
      {busy?<div className="center"><Loading>{t('Running hybrid retrieval')}</Loading></div>
      :result?<SearchResults result={result}/>
      :<Empty icon={Search} title={t('No retrieval yet')} text={t('Choose a branch and run a query to inspect ranked context.')}/>}
    </section>
  </div>
}

function SearchResults({result}:{result:SearchResponse}){
  const {t}=useI18n()
  const [tab,setTab]=useState<'ranked'|'formatted'>('formatted')
  const tabGlide=useGlide<HTMLDivElement>('button',[tab],{hover:false})
  return <>
    <div className="result-summary">
      <div><span>{t('Latency')}</span><strong>{ms(result.duration_ms)}</strong></div>
      <div><span>{t('Candidates')}</span><strong>{result.candidate_count}</strong></div>
      <div><span>{t('Selected')}</span><strong>{result.hits?.length||0}</strong></div>
      <div><span>{t('Est. tokens')}</span><strong>{compact(result.token_estimate)}</strong></div>
      {result.degraded&&<span className="status-pill warn"><i className="status-dot warn"/><em>{t('DETERMINISTIC FALLBACK')}</em></span>}
    </div>
    <div className="tab-switch glide" ref={tabGlide.ref}>
      {tabGlide.layer}
      <button className={tab==='formatted'?'active':''} onClick={()=>setTab('formatted')}>{t('BCE response')}</button>
      <button className={tab==='ranked'?'active':''} onClick={()=>setTab('ranked')}>{t('Ranked fragments')}</button>
    </div>
    {tab==='ranked'
      ?<div className="hit-list">{result.hits?.map((hit,i)=><article className="search-hit" key={`${hit.path}-${i}`}>
        <header>
          <span className="rank">{String(i+1).padStart(2,'0')}</span>
          <div className="hit-path"><strong title={hit.path}>{hit.path}</strong><small>{t('Lines')} {hit.start_line}–{hit.end_line}</small></div>
          <Score value={hit.score}/>
        </header>
        <pre>{hit.content}</pre>
        <footer>
          <span><i className="score-dot path-lex"/>{t('Lexical')} {hit.lexical_score.toFixed(2)}</span>
          <span><i className="score-dot path-str"/>{t('Path')} {hit.path_score.toFixed(2)}</span>
          <span><i className="score-dot path-str"/>{t('Symbol')} {hit.symbol_score.toFixed(2)}</span>
          <span><i className="score-dot path-sem"/>{t('Semantic')} {(hit.semantic_score||0).toFixed(2)}</span>
          {!!hit.rerank_score&&<span><i className="score-dot score-dot-rr"/>{t('Rerank')} {hit.rerank_score.toFixed(2)}</span>}
        </footer>
      </article>)}</div>
      :<pre className="ace-output">{result.formatted_retrieval}</pre>}
  </>
}
