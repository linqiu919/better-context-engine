import { useEffect, useRef, useState } from 'react'
import { Button, Loading, Select } from '@geist-ui/core'
import { Play } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ManagedProject, ProjectRow, SearchResponse } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Empty } from '../components/Empty'
import { Score } from '../components/Score'
import { compact, ms, projectLabel } from '../lib/format'
import { useGlide } from '../hooks/useGlide'
import { useResource } from '../hooks/useResource'
import { indexState } from '../lib/indexState'
import { LoadError } from '../components/LoadError'

const projectKey=(p:ProjectRow)=>p.kind==='managed'?'managed:'+p.id:(p.owner_id||'')+p.name+'\n'+(p.branch||'')

// SearchPage runs a retrieval against one of the user's ready projects and
// shows why each fragment was selected (BCE response + ranked hits).
export function SearchPage(){
  const {t}=useI18n()
  const [selectedKey,setSelectedKey]=useState(''),[query,setQuery]=useState('')
  const [result,setResult]=useState<SearchResponse|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('')
  const runSeq=useRef(0)
  useEffect(()=>()=>{runSeq.current++},[])
  const isReady=(p:ProjectRow)=>indexState(p).kind==='ready'
  // Same lifecycle reading as the projects table: an empty snapshot shows
  // "—", never a perpetual "Indexing".
  // Managed projects carry a source suffix so same-named MCP rows stay apart.
  const optionLabel=(p:ProjectRow)=>{const s=indexState(p),name=projectLabel(p.name,p.branch)+(p.kind==='managed'?(p.git?' · Git':' · Push'):'');return s.kind==='ready'?name:s.kind==='indexing'?`${name} · ${t('Indexing')} ${s.pct}%`:`${name} · —`}
  const list=useResource(()=>Promise.all([
    api<{projects:ProjectRow[]}>('/api/v1/me/ace-projects'),
    api<{projects:ManagedProject[]}>('/api/v1/me/managed-projects'),
  ]).then(([mcp,managed])=>[...mcp.projects,...managed.projects as ProjectRow[]].filter(p=>p.snapshot_id)),[])
  const projects=list.data||[]
  useEffect(()=>{
    if(!projects.length)return
    if(selectedKey&&projects.some(p=>projectKey(p)===selectedKey))return
    const first=projects.find(isReady)
    if(first)setSelectedKey(projectKey(first))
  },[projects,selectedKey])
  const selectedProject=projects.find(p=>projectKey(p)===selectedKey)
  const snapshotID=selectedProject?.snapshot_id||''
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
  return <>
    <PageHeader title={t('Search inspect')} description={t('See exactly why a context fragment was selected.')}/>
    <div className="search-workbench">
      <section className="query-panel">
        <label>{t('Project')}</label>
        <Select width="100%" value={selectedKey} onChange={v=>setSelectedKey(String(v))}>
          {projects.map(p=><Select.Option key={projectKey(p)} value={projectKey(p)} disabled={!isReady(p)}>{optionLabel(p)}</Select.Option>)}
        </Select>
        {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
        <label>{t('Information request')}</label>
        <textarea value={query} onChange={e=>setQuery(e.target.value)} rows={7} placeholder={t('e.g. Where is authentication implemented?')}/>
        <div className="query-hints"><span>{t('Natural language')}</span><span>{t('Account token budget')}</span><span>{t('Workspace overlay')}</span></div>
        <div className="query-actions"><Button auto type="secondary" icon={<Play/>} loading={busy} disabled={!snapshotID||!query.trim()} onClick={run}>{t('Run retrieval')}</Button></div>
        {error&&<p className="form-error">{t(error)}</p>}
      </section>
      <section className="result-panel">
        {busy?<div className="center"><Loading>{t('Running hybrid retrieval')}</Loading></div>
        :result?<SearchResults result={result}/>
        :<Empty title={t('No retrieval yet')} text={t('Choose a project and run a query to inspect ranked context.')}/>}
      </section>
    </div>
  </>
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
