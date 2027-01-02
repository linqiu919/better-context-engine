import { useEffect, useRef, useState } from 'react'
import { Select } from '../components/Select'
import { Button } from '../components/Button'
import { CheckInCircle, ChevronRight, X, XCircle } from '../icons'
import { api, jsonBody } from '../api'
import type { ModelTestResult, RetrievalSettings } from '../types'
import { useI18n } from '../i18n'
import { address, need, whole, type SettingProblem } from '../lib/checks'
import { Panel } from '../components/Panel'
import { useReveal } from '../hooks/useReveal'
import { FieldError } from '../components/Field'
import { Segmented } from '../components/Segmented'
import { SettingRow, Toggle } from '../components/SettingRow'
import { ApiKeysField, keyEditsPayload, sameOrigin, type ApiKeyName, type KeyEdit, type KeyEdits } from '../components/ApiKeysField'

type Update=<K extends keyof RetrievalSettings>(key:K,value:RetrievalSettings[K])=>void
type OverrideKey='enhancer_overrides'|'query_overrides'|'summary_overrides'
const OVERRIDES:[OverrideKey,string,string,string][]=[
  ['enhancer_overrides','Enhancer parameter overrides','Prompt enhancement requests.','{"reasoning_effort":"none"}'],
  ['query_overrides','Search helper parameter overrides','Query expansion and question splitting requests.','{"reasoning":{"effort":"low"},"max_tokens":1024}'],
  ['summary_overrides','Summary parameter overrides','Code summary requests.','{"enable_thinking":false}'],
]
const FORMATS=[['openai','OpenAI'],['claude','Claude'],['gemini','Gemini']] as const
const FORMAT_URL={openai:'https://api.openai.com/v1',claude:'https://api.anthropic.com',gemini:'https://generativelanguage.googleapis.com'}
// How much a model thinks. minimal is only what a service may turn low into.
const EFFORT:Record<string,string>={'':'Automatic',auto:'Automatic',off:'Off',minimal:'Minimal',low:'Low',medium:'Medium',high:'High',xhigh:'Highest'}
const EFFORTS=['','off','low','medium','high','xhigh'] as const
const PROVIDERS=[['openai-compatible','OpenAI-compatible'],['ollama','Ollama']] as const

function validOverrides(raw:string){
  if(raw&&new TextEncoder().encode(raw).length>4096)return false
  if(!raw?.trim())return true
  try{
    const value=JSON.parse(raw)
    return value!==null&&typeof value==='object'&&!Array.isArray(value)
  }catch{return false}
}
const invalidOverrides=(settings:RetrievalSettings)=>OVERRIDES.some(([key])=>!validOverrides(settings[key]))

// modelProblems says what is wrong with the model settings. An address that was
// not touched is left alone.
export function modelProblems(t:(key:string,values?:Record<string,string|number>)=>string,s:RetrievalSettings,stored:RetrievalSettings):SettingProblem[]{
  const rerank=s.reranker_enabled,organize=s.organizer_enabled,own=organize&&s.organizer_separate
  const url=(key:'embedding_url'|'reranker_url'|'enhancer_url'|'organizer_url',shown=true):SettingProblem=>[key,shown,shown&&need(t,t('Service URL'),s[key])||s[key]!==stored[key]&&address(t,t('Service URL'),s[key])]
  return [
    url('embedding_url'),['embedding_model',true,need(t,t('Model'),s.embedding_model)],
    ['embedding_dimensions',true,whole(t,t('Dimensions'),s.embedding_dimensions||'',128,8192,true)],
    url('reranker_url',rerank&&s.reranker_separate),['reranker_model',rerank,need(t,t('Model'),s.reranker_model)],
    ['reranker_top_k',rerank,whole(t,t('Results to rerank (Top-K)'),s.reranker_top_k||'',1,200)],
    url('enhancer_url'),['enhancer_model',true,need(t,t('Enhancer model'),s.enhancer_model)],
    ['enhancer_reasoning_tokens',usesOpenRouter(s),whole(t,t('Reasoning tokens'),s.enhancer_reasoning_tokens??1536,0,8192)],
    ['summary_model',true,need(t,t('Summary model'),s.summary_model)],['summary_budget',true,whole(t,t('Summary budget'),s.summary_budget,0,500)],
    ...OVERRIDES.map(([key]):SettingProblem=>[key,true,!validOverrides(s[key])&&t('Enter a JSON object of up to 4096 bytes or leave blank.')]),
    url('organizer_url',own),['organizer_model',own,own&&need(t,t('Model'),s.organizer_model)],
    ['organizer_output_tokens',organize,whole(t,t('Longest answer (tokens)'),s.organizer_output_tokens||'',1000,16000)],
    ['organizer_daily_limit',organize,whole(t,t('Runs per person and day'),s.organizer_daily_limit||'',1,100)],
  ]
}
const usesOpenRouter=(s:RetrievalSettings)=>s.enhancer_url.includes('openrouter')

// ModelPanels edits the model connections: embedding, reranking (which may borrow
// the embedding service), the language models and the one that organizes
// memories (which may borrow the language model).
export function ModelPanels({settings,stored,keyEdits,dirty,wrong,update,onKeyEdit}:{wrong:(key:string)=>string|undefined;settings:RetrievalSettings;stored:RetrievalSettings;keyEdits:KeyEdits;dirty:Set<string>;update:Update;onKeyEdit:(name:ApiKeyName,edit:KeyEdit)=>void}){
  const {t}=useI18n()
  const embedding=useModelTest('semantic',settings,keyEdits,'embedding')
  const reranker=useModelTest('semantic',settings,keyEdits,'reranker')
  const language=useModelTest('language',settings,keyEdits)
  const organizer=useModelTest('organizer',settings,keyEdits)
  const rerankRows=useReveal(settings.reranker_enabled),organizerRows=useReveal(settings.organizer_enabled)

  type TextKey='embedding_url'|'embedding_model'|'reranker_url'|'reranker_model'|'enhancer_url'|'enhancer_model'|'summary_model'|'organizer_url'|'organizer_model'
  const text=(key:TextKey,label:string,placeholder:string,hint?:string,after?:React.ReactNode,optional?:boolean)=><SettingRow label={label} hint={hint} optional={optional} error={wrong(key)} changed={dirty.has(key)}>
    <input className="setting-input" aria-label={label} aria-invalid={!!wrong(key)||undefined} spellCheck={false} value={settings[key]} placeholder={placeholder} onChange={e=>update(key,e.target.value)}/>{after}
  </SettingRow>
  const number=(key:'embedding_dimensions'|'reranker_top_k'|'summary_budget'|'enhancer_reasoning_tokens'|'organizer_output_tokens'|'organizer_daily_limit',value:number|'',label:string,min:number,max:number,extra:{hint?:string;placeholder?:string;after?:React.ReactNode;optional?:boolean}={})=><SettingRow label={label} hint={extra.hint} optional={extra.optional} error={wrong(key)} changed={dirty.has(key)}>
    <input className="setting-input short" type="number" aria-label={label} aria-invalid={!!wrong(key)||undefined} min={min} max={max} value={value} placeholder={extra.placeholder} onChange={e=>update(key,Number(e.target.value)||0)}/>{extra.after}
  </SettingRow>
  const provider=(key:'embedding_provider'|'enhancer_provider')=><SettingRow label={t('Provider')} changed={dirty.has(key)}>
    <Segmented large value={settings[key]} options={PROVIDERS} label={t('Provider')} onChange={v=>update(key,v)}/>
  </SettingRow>
  const keys=(name:ApiKeyName,url:'embedding_url'|'reranker_url'|'enhancer_url'|'organizer_url',note?:string)=><ApiKeysField stored={settings[`${name}s`]} edit={keyEdits[name]} changed={dirty.has(name)} note={note}
    moved={!!settings[url].trim()&&!sameOrigin(stored[url],settings[url])} onChange={edit=>onKeyEdit(name,edit)}/>
  const reembeds=(key:string)=>dirty.has(key)&&<small className="setting-hint warn">{t('Saving re-embeds every project, which takes time and incurs API usage.')}</small>
  const openRouter=usesOpenRouter(settings)
  const overrides=OVERRIDES.filter(([key])=>settings[key]?.trim()).length

  return <div className="settings-stack">
    <Panel title={t('Embedding')} sub={t('Converts code and queries into vectors for semantic search.')} actions={<TestButton test={embedding}/>} flush>
      <TestDetails test={embedding}/>
      {provider('embedding_provider')}
      {text('embedding_url',t('Service URL'),'https://api.voyageai.com/v1')}
      {keys('embedding_api_key','embedding_url')}
      {text('embedding_model',t('Model'),'voyage-code-4',undefined,reembeds('embedding_model'))}
      {number('embedding_dimensions',settings.embedding_dimensions||'',t('Dimensions'),128,8192,{optional:true,hint:t('Leave blank to use the model default.'),placeholder:t('Model default'),after:reembeds('embedding_dimensions')})}
      {settings.embedding_provider!=='ollama'&&<More title={t('API compatibility')} note={settings.embedding_input_type?t('input_type enabled'):''}>
        <SettingRow inline label={t('Distinguish query & document (input_type)')} changed={dirty.has('embedding_input_type')}
          hint={t('Tells the model whether each input is a query or a code document. Enable it for services such as Voyage AI; keep it off for standard OpenAI endpoints.')}>
          <Toggle label={t('Distinguish query & document (input_type)')} checked={settings.embedding_input_type} onChange={v=>update('embedding_input_type',v)}/>
        </SettingRow>
        {settings.embedding_dimensions>0&&<SettingRow label={t('Dimensions field')} changed={dirty.has('embedding_dimensions_field')}>
          <Select field label={t('Dimensions field')} value={settings.embedding_dimensions_field||'dimensions'} options={[['dimensions',`dimensions (${t('Standard OpenAI')})`],['output_dimension',`output_dimension (${t('Voyage AI')})`]]} onChange={v=>update('embedding_dimensions_field',v)}/>
        </SettingRow>}
      </More>}
    </Panel>

    <Panel title={t('Rerank')} sub={t('Rescores the top fused results to improve their order.')} flush
      actions={<>{settings.reranker_enabled&&<TestButton test={reranker}/>}<Toggle label={t('Enable reranking')} checked={settings.reranker_enabled} onChange={v=>update('reranker_enabled',v)}/></>}>
      {settings.reranker_enabled&&<div className={rerankRows}>
        <TestDetails test={reranker}/>
        <SettingRow label={t('Connection')} changed={dirty.has('reranker_separate')}>
          <Segmented large value={settings.reranker_separate?'separate':'shared'} label={t('Connection')} onChange={v=>update('reranker_separate',v==='separate')}
            options={[['shared',t('Use the embedding service')],['separate',t('Separate service')]] as const}/>
        </SettingRow>
        {settings.reranker_separate&&<>
          {text('reranker_url',t('Service URL'),'https://api.jina.ai/v1',t('Jina/Cohere-compatible endpoint; /rerank is appended automatically.'))}
          {keys('reranker_api_key','reranker_url',t('Keys of the embedding service are never sent to this address.'))}
        </>}
        {text('reranker_model',t('Model'),'rerank-2.5')}
        {number('reranker_top_k',settings.reranker_top_k||'',t('Results to rerank (Top-K)'),1,200)}
      </div>}
    </Panel>

    <Panel title={t('Language models')} sub={t('Shared by prompt enhancement, search helpers and code summaries.')} actions={<TestButton test={language} disabled={invalidOverrides(settings)}/>} flush>
      <TestDetails test={language}/>
      {provider('enhancer_provider')}
      {text('enhancer_url',t('Service URL'),'https://api.siliconflow.cn/v1')}
      {keys('enhancer_api_key','enhancer_url')}
      {/* OpenRouter fronts many upstream providers for one model; the listed
          slugs are tried first, in order, before its own routing. */}
      {openRouter&&<ProviderTagsRow value={settings.enhancer_providers??[]} changed={dirty.has('enhancer_providers')} onChange={v=>update('enhancer_providers',v)}/>}
      {text('enhancer_model',t('Enhancer model'),'Qwen/Qwen3.5-9B',t('Also used for query expansion and question splitting.'))}
      {/* The built-in reasoning selector is specific to OpenRouter. */}
      {openRouter&&<>
        <SettingRow label={t('Enhancer reasoning effort')} changed={dirty.has('enhancer_reasoning_effort')}>
          <Select field label={t('Enhancer reasoning effort')} value={settings.enhancer_reasoning_effort||'auto'} options={[['auto',t('Auto (off when allowed)')],...['minimal','low','medium','high'].map((v):[string,string]=>[v,v])]} onChange={v=>update('enhancer_reasoning_effort',v==='auto'?'':v)}/>
        </SettingRow>
        {number('enhancer_reasoning_tokens',settings.enhancer_reasoning_tokens??1536,t('Reasoning tokens'),0,8192)}
      </>}
      {text('summary_model',t('Summary model'),'Qwen/Qwen3-8B')}
      {number('summary_budget',settings.summary_budget,t('Summary budget'),0,500,{hint:t('Maximum model calls per embedding round. At 0, descriptions are generated by rules only.')})}
      <More title={t('Advanced parameter overrides')} note={overrides?t('{n} set',{n:overrides}):''} initialOpen={invalidOverrides(settings)}>
        {OVERRIDES.map(([key,label,hint,example])=>{const invalid=!validOverrides(settings[key]);return <SettingRow key={key} optional label={t(label)} hint={t(hint)} changed={dirty.has(key)}>
          <textarea className="setting-input" rows={2} spellCheck={false} aria-label={t(label)} aria-invalid={invalid||undefined} placeholder={example} value={settings[key]??''} onChange={e=>update(key,e.target.value)}/>
          <FieldError text={invalid?t('Enter a JSON object of up to 4096 bytes or leave blank.'):undefined}/>
        </SettingRow>})}
        <div className="setting-notes">
          <p>{t('Each value is a JSON object of up to 4096 bytes, merged into the matching requests. Use null to remove a field or leave blank to reset. Do not enter API keys here.')}</p>
          <p>{t('Overriding token limits changes the default output length and can truncate prompts, expansions or summaries.')}</p>
          {openRouter&&<p>{t('JSON thinking parameters take priority over the OpenRouter options above.')}</p>}
        </div>
      </More>
    </Panel>

    <Panel title={t('AI organizing')} sub={t('Organizes memories and splits imported documents into rules.')} flush
      actions={<>{settings.organizer_enabled&&<TestButton test={organizer}/>}<Toggle label={t('Enable AI organizing')} checked={settings.organizer_enabled} onChange={v=>update('organizer_enabled',v)}/></>}>
      {settings.organizer_enabled&&<div className={organizerRows}>
        <TestDetails test={organizer}/>
        <SettingRow label={t('Connection')} changed={dirty.has('organizer_separate')}>
          <Segmented large value={settings.organizer_separate?'separate':'shared'} label={t('Connection')} onChange={v=>update('organizer_separate',v==='separate')}
            options={[['shared',t('Use the language model')],['separate',t('Separate service')]] as const}/>
        </SettingRow>
        {settings.organizer_separate&&<>
          <SettingRow label={t('Interface')} changed={dirty.has('organizer_format')}>
            <Segmented large value={settings.organizer_format} options={FORMATS} label={t('Interface')} onChange={v=>update('organizer_format',v)}/>
          </SettingRow>
          {text('organizer_url',t('Service URL'),FORMAT_URL[settings.organizer_format])}
          {keys('organizer_api_key','organizer_url',t('Keys of the language model are never sent to this address.'))}
        </>}
        {text('organizer_model',t('Model'),settings.organizer_separate?'':settings.enhancer_model,settings.organizer_separate?undefined:t('Leave blank to use the enhancer model.'),undefined,!settings.organizer_separate)}
        <SettingRow label={t('Thinking effort')} hint={t('What a model does not offer becomes the nearest effort it does.')} changed={dirty.has('organizer_effort')}>
          <Segmented large value={settings.organizer_effort} options={EFFORTS.map(v=>[v,t(EFFORT[v])] as const)} label={t('Thinking effort')} onChange={v=>update('organizer_effort',v)}/>
        </SettingRow>
        {number('organizer_output_tokens',settings.organizer_output_tokens||'',t('Longest answer (tokens)'),1000,16000,{hint:t('Without the thinking, for which room is added.')})}
        {number('organizer_daily_limit',settings.organizer_daily_limit||'',t('Runs per person and day'),1,100,{hint:t('Not counted towards searches and enhancements.')})}
      </div>}
    </Panel>
  </div>
}

// More folds the settings few deployments touch; note says what is set inside.
function More({title,note,initialOpen=false,children}:{title:string;note:string;initialOpen?:boolean;children:React.ReactNode}){
  const [open,setOpen]=useState(initialOpen)
  return <details className="setting-more" open={open} onToggle={e=>setOpen(e.currentTarget.open)}>
    <summary><ChevronRight size={14} aria-hidden="true"/>{title}{note&&<em>{note}</em>}</summary>
    {children}
  </details>
}

// ProviderTagsRow edits the ordered OpenRouter provider slug list: Enter or
// comma commits a tag, Backspace on an empty input removes the last one.
function ProviderTagsRow({value,changed,onChange}:{value:string[];changed:boolean;onChange:(v:string[])=>void}){
  const {t}=useI18n()
  const [draft,setDraft]=useState('')
  const commit=()=>{
    const added=draft.split(/[\s,]+/).map(v=>v.trim()).filter(v=>v&&!value.includes(v))
    if(added.length)onChange([...value,...added])
    setDraft('')
  }
  return <SettingRow optional label={t('OpenRouter providers')} hint={t('Provider slugs tried first, in order; OpenRouter falls back to its own routing if all are unavailable. Leave empty for default routing.')} changed={changed}>
    <div className="tag-input">
      {value.map((p,i)=><span key={p} className="tag-chip"><em>{i+1}</em>{p}<button type="button" onClick={()=>onChange(value.filter(v=>v!==p))} aria-label={t('Remove')}><X size={11}/></button></span>)}
      <input value={draft} aria-label={t('OpenRouter providers')} onChange={e=>setDraft(e.target.value)} onBlur={commit}
        onKeyDown={e=>{
          if(e.key==='Enter'||e.key===','){e.preventDefault();commit()}
          else if(e.key==='Backspace'&&!draft&&value.length)onChange(value.slice(0,-1))
        }}
        placeholder={value.length?'':'deepinfra, together, …'}/>
    </div>
  </SettingRow>
}

// useModelTest probes the current (possibly unsaved) form values against the
// live provider. Results are dropped whenever the form changes so a stale pass
// never vouches for edited values; the sequence number also drops a test still
// in flight when the form changed, instead of letting it land late. only keeps
// one model's check; when the server stopped before reaching it, the checks it
// did return explain why.
type ModelTestState={busy:boolean;error:string;checks:ModelTestResult['checks'];run:()=>void}
function useModelTest(target:'semantic'|'language'|'organizer',settings:RetrievalSettings,keyEdits:KeyEdits,only?:string):ModelTestState{
  const {t}=useI18n()
  const [busy,setBusy]=useState(false)
  const [checks,setChecks]=useState<ModelTestResult['checks']>([])
  const [error,setError]=useState('')
  const seq=useRef(0)
  useEffect(()=>{seq.current++;setChecks([]);setError('');setBusy(false)},[settings,keyEdits])
  useEffect(()=>()=>{seq.current++},[])
  const run=async()=>{
    const id=++seq.current
    setBusy(true);setChecks([]);setError('')
    try{
      const v=await api<ModelTestResult>('/api/v1/admin/settings/retrieval/test',{method:'POST',...jsonBody({target,settings,key_edits:keyEditsPayload(keyEdits)})})
      const own=v.checks.filter(c=>c.name===only)
      if(id===seq.current)setChecks(own.length?own:v.checks)
    }catch(e){if(id===seq.current)setError(t((e as Error).message))}
    finally{if(id===seq.current)setBusy(false)}
  }
  return {busy,error,checks,run}
}
function TestButton({test,disabled}:{test:ModelTestState;disabled?:boolean}){
  const {t}=useI18n()
  const {checks}=test,passed=checks.length>0&&checks.every(c=>c.ok),effort=checks.find(c=>c.effort)?.effort
  return <>
    {passed&&<span className="test-passed" role="status">{t('Connected · {n} ms',{n:Math.max(...checks.map(c=>c.ms))})}{effort&&` · ${t('Thinking: {effort}',{effort:t(EFFORT[effort]||effort)})}`}</span>}
    <Button auto scale={.7} loading={test.busy} disabled={disabled} title={t('Tests the values in this card before saving.')} onClick={test.run}>{t('Test connection')}</Button>
  </>
}
// TestDetails lists the checks when a single line cannot say it all: several
// models, or a failure.
export function TestDetails({test}:{test:ModelTestState}){
  const {t}=useI18n()
  const {checks,error}=test
  const label:Record<string,string>={embedding:t('Embedding model'),reranker:t('Reranker model'),enhancer:t('Enhancer model'),expansion:t('Query expansion'),decompose:t('Question splitting'),summary:t('Summary model'),organizer:t('Organizing model')}
  if(!error&&(!checks.length||checks.length===1&&checks[0].ok))return null
  return <div className="mc-test">
    {error&&<p className="form-error" role="alert">{error}</p>}
    {checks.length>0&&<ul className="mc-test-results">
      {checks.map(c=><li key={c.name} className={c.ok?'ok':'bad'}>
        {c.ok?<CheckInCircle size={14}/>:<XCircle size={14}/>}
        <div>
          <strong>{label[c.name]??c.name}</strong><code>{c.model||'—'}</code>{c.ms>0&&<span className="mc-test-ms">{c.ms} ms</span>}
          <p>{c.detail}</p>
        </div>
      </li>)}
    </ul>}
  </div>
}
