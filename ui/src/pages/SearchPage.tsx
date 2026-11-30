import { useEffect, useRef, useState } from 'react'
import { Button, Loading, Select } from '@geist-ui/core'
import { Play } from '@geist-ui/icons'
import { APIError, api, jsonBody } from '../api'
import type { AceProject, SearchResponse } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Empty } from '../components/Empty'
import { Score } from '../components/Score'
import { compact, ms, projectLabel } from '../lib/format'
import { useGlide } from '../hooks/useGlide'
import { indexState } from '../lib/indexState'
import { LoadError } from '../components/LoadError'
import { canInspect, projectKey, projectChoiceQualifier } from '../lib/projects'

// SearchPage runs a retrieval against one of the user's ready projects and
// shows why each fragment was selected (ACE response + ranked hits).
export function SearchPage(){
  const {t}=useI18n()
  const [projects,setProjects]=useState<AceProject[]>([]),[project,setProject]=useState(''),[query,setQuery]=useState('')
  const [result,setResult]=useState<SearchResponse|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('')
  const [listError,setListError]=useState(''),[listLoading,setListLoading]=useState(false)
  const requestSequence=useRef(0),listSequence=useRef(0)
  const isReady=canInspect
  const selected=projects.find(p=>projectKey(p)===project)
  // Same lifecycle reading as the projects table: an empty snapshot shows
  // "—", never a perpetual "Indexing".
  const optionLabel=(p:AceProject)=>{const s=indexState(p),qualifier=projectChoiceQualifier(p,projects,t(p.source==='git'?'Git managed':'MCP workspace')),name=projectLabel(p.name,p.branch)+(qualifier?` · ${qualifier}`:'');return isReady(p)?name:!p.snapshot_id?`${name} · ${t('Not published')}`:s.kind==='indexing'?`${name} · ${t('Indexing')} ${s.pct}%`:`${name} · —`}
  const loadProjects=(preferredProject?:string)=>{
    const sequence=++listSequence.current
    requestSequence.current++
    setListError('');setListLoading(true);setResult(null);setError('');setBusy(false)
    api<{projects:AceProject[]}>('/api/v1/me/ace-projects?include_git=true').then(v=>{
      if(sequence!==listSequence.current)return
      const items=v.projects||[]
      setProjects(items)
      const requested=new URLSearchParams(location.hash.split('?')[1]||'').get('project')
      setProject(cur=>{
        const target=preferredProject||requested||cur
        return items.some(p=>projectKey(p)===target)?target:preferredProject?'':projectKeyOrEmpty(items.find(isReady))
      })
    }).catch(e=>{if(sequence===listSequence.current)setListError((e as Error).message)}).finally(()=>{if(sequence===listSequence.current)setListLoading(false)})
  }
  useEffect(()=>{loadProjects();const change=()=>{if(location.hash.split('?')[0]==='#search')loadProjects()};window.addEventListener('hashchange',change);return()=>{listSequence.current++;requestSequence.current++;window.removeEventListener('hashchange',change)}},[])
  const run=async()=>{
    if(busy||!selected||!isReady(selected)||listLoading||!query.trim())return
    // A failed run clears the previous result so its fragments are never
    // shown under the new query's error.
    setBusy(true);setError('')
    const sequence=++requestSequence.current
    try{const response=await api<SearchResponse>('/api/v1/search/inspect',{method:'POST',...jsonBody({snapshot_id:selected.snapshot_id,query,max_output_length:0})});if(sequence===requestSequence.current)setResult(response)}
    catch(e){
      if(sequence!==requestSequence.current)return
      if(e instanceof APIError&&e.status===404){
        loadProjects(project)
        setError(t('This snapshot is no longer available. Please retry after the project list reloads.'))
      }else setError((e as Error).message)
      setResult(null)
    }
    finally{if(sequence===requestSequence.current)setBusy(false)}
  }
  return <>
    <PageHeader title={t('Search inspect')} description={t('See exactly why a context fragment was selected.')}/>
    <div className="search-workbench">
      <section className="query-panel">
        <label>{t('Project')}</label>
        <Select width="100%" value={project} disabled={busy||listLoading} onChange={v=>{setProject(String(v));setResult(null);setError('')}}>
          {projects.map(p=><Select.Option key={projectKey(p)} value={projectKey(p)} title={p.source==='git'?p.remote_url:undefined} disabled={!isReady(p)}>{optionLabel(p)}</Select.Option>)}
        </Select>
        {listError&&<LoadError error={listError} onRetry={()=>loadProjects(project)}/>}
        <label>{t('Information request')}</label>
        <textarea value={query} disabled={busy} onChange={e=>{setQuery(e.target.value);setResult(null);setError('')}} rows={7} placeholder={t('e.g. Where is authentication implemented?')}/>
        <div className="query-hints"><span>{t('Natural language')}</span><span>{t('Account token budget')}</span><span>{t('Workspace overlay')}</span></div>
        <div className="query-actions"><Button auto type="secondary" icon={<Play/>} loading={busy} disabled={!selected||!isReady(selected)||!query.trim()||listLoading} onClick={run}>{t('Run retrieval')}</Button></div>
        {error&&<p className="form-error">{error}</p>}
      </section>
      <section className="result-panel">
        {busy?<div className="center"><Loading>{t('Running hybrid retrieval')}</Loading></div>
        :result?<SearchResults result={result}/>
        :<Empty title={t('No retrieval yet')} text={t('Choose a project and run a query to inspect ranked context.')}/>}
      </section>
    </div>
  </>
}

const projectKeyOrEmpty=(p?:AceProject)=>p?projectKey(p):''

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
