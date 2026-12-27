import { useEffect, useRef, useState } from 'react'
import { Button, Loading, Select } from '@geist-ui/core'
import { CheckInCircle, ChevronDown, X, XCircle } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ModelTestResult, RetrievalSettings, SystemSettings } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Setting } from '../components/Setting'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'
import { ConfigRevisionsPanel } from './ConfigRevisionsPanel'
import { DEFAULT_RRF_DRAFT, isDefaultRRFWeights, rrfWeightsToDraft, validateRRFWeights, type RRFWeightDraft, type RRFWeightKey } from '../lib/rrfWeights'

function validOverrides(raw:string){
  if(raw&&new TextEncoder().encode(raw).length>4096)return false
  if(!raw?.trim())return true
  try{
    const value=JSON.parse(raw)
    return value!==null&&typeof value==='object'&&!Array.isArray(value)
  }catch{return false}
}

function ParameterOverrides({label,value,example,onChange}:{label:string;value:string;example:string;onChange:(value:string)=>void}){
  const {t}=useI18n()
  const invalid=!validOverrides(value)
  return <Setting label={label}>
    <textarea className="api-keys-input" rows={3} spellCheck={false} aria-invalid={invalid}
      placeholder={example} value={value??''} onChange={e=>onChange(e.target.value)}/>
    {invalid&&<small role="alert" className="form-error">{t('Enter a JSON object of up to 4096 bytes or leave blank.')}</small>}
  </Setting>
}

function invalidOverrides(settings:RetrievalSettings){
  return !validOverrides(settings.enhancer_overrides)||!validOverrides(settings.summary_overrides)||!validOverrides(settings.query_overrides)
}

export function InfrastructurePage(){
  const {t}=useI18n()
  const loaded=useResource(()=>api<RetrievalSettings>('/api/v1/admin/settings/retrieval'),[])
  const settings=loaded.data,setSettings=loaded.setData
  const [busy,setBusy]=useState(false)
  const [saved,setSaved]=useState(false)
  const [error,setError]=useState('')
  // Track explicit API-key edits separately: the server never sends plaintext
  // keys back, so untouched key fields are omitted from PATCH to preserve the
  // stored credentials while an explicit edit or clear sends the new value.
  const [overridesOpen,setOverridesOpen]=useState<boolean>()
  const popupHostRef=useRef<HTMLDivElement>(null)
  const getPopupContainer=()=>popupHostRef.current||document.body
  const [embedKeyDirty,setEmbedKeyDirty]=useState(false)
  const [enhancerKeyDirty,setEnhancerKeyDirty]=useState(false)
  const [rerankKeyDirty,setRerankKeyDirty]=useState(false)
  const [rrfDraft,setRrfDraft]=useState<RRFWeightDraft|null>(null)
  const activeRrfDraft=rrfDraft??rrfWeightsToDraft(settings?.rrf_weights)
  const rrfValidation=validateRRFWeights(activeRrfDraft)
  const isDefaultRRF=isDefaultRRFWeights(activeRrfDraft)
  // An edit makes the last save outcome stale: drop the "saved" / error line.
  const update=<K extends keyof RetrievalSettings>(key:K,value:RetrievalSettings[K])=>{setSettings(current=>current?{...current,[key]:value}:current);setSaved(false);setError('')}
  const updateRRF=(key:RRFWeightKey,value:string)=>{setRrfDraft(current=>({...(current??rrfWeightsToDraft(settings?.rrf_weights)),[key]:value}));setSaved(false);setError('')}
  const resetRRFWeights=()=>{setRrfDraft({...DEFAULT_RRF_DRAFT});setSaved(false);setError('')}
  const save=async()=>{
    if(!settings)return
    if(invalidOverrides(settings)){setError(t('Enter a JSON object of up to 4096 bytes or leave blank.'));return}
    if(settings.reranker_enabled&&settings.reranker_separate&&!settings.reranker_url.trim()){setSaved(false);setError(t('A separate reranker needs its own service URL.'));return}
    const coarseMode=settings.vector_coarse_mode||'on'
    if(coarseMode!=='off'&&(settings.vector_coarse_n<200||settings.vector_coarse_n>20000)){setSaved(false);setError(t('Coarse candidates (N) must be between 200 and 20000.'));return}
    if(!rrfValidation.ok)return
    setBusy(true);setSaved(false);setError('')
    try{
      const payload:Record<string,unknown>={...settings,rrf_weights:rrfValidation.weights}
      if(coarseMode==='off'&&(settings.vector_coarse_n<200||settings.vector_coarse_n>20000))delete payload.vector_coarse_n
      delete payload.embedding_api_key
      delete payload.enhancer_api_key
      delete payload.embedding_api_key_masked
      delete payload.enhancer_api_key_masked
      delete payload.reranker_api_key
      delete payload.reranker_api_key_masked
      if(rerankKeyDirty)payload.reranker_api_key=settings.reranker_api_key
      if(embedKeyDirty)payload.embedding_api_key=settings.embedding_api_key
      if(enhancerKeyDirty)payload.enhancer_api_key=settings.enhancer_api_key
      setSettings(await api<RetrievalSettings>('/api/v1/admin/settings/retrieval',{method:'PATCH',...jsonBody(payload)}))
      setRrfDraft(null)
      setEmbedKeyDirty(false);setEnhancerKeyDirty(false);setRerankKeyDirty(false)
      setSaved(true)
    }catch(e){setError(t((e as Error).message))}
    finally{setBusy(false)}
  }
  if(!settings)return loaded.error?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>
  return <>
    <PageHeader title={t('System settings')} description={t('Model endpoints for retrieval plus system-level switches.')}/>
    <SystemSwitches/>
    <div className="settings-popup-host" ref={popupHostRef}>
    <Panel title={t('Retrieval configuration')}>
      <p className="settings-intro">{t('Only administrators can change these values. Changes are persisted and audited.')}</p>
      {/* Two symmetric provider blocks, same field order: provider → URL →
          keys → models. Each block owns its credentials; the old shared-key
          section is gone (the env-level fallback still exists server-side). */}
      {/* One card per provider connection, both with the same anatomy:
          head (path eyebrow + role) → connection cluster → models cluster.
          The rerank feature nests inside the semantic card with its toggle
          as the block's master switch. */}
      <div className="model-cards">
        <section className="model-card model-card-semantic">
          <header className="model-card-head">
            <span className="mc-eyebrow">SEMANTIC · EMBEDDING + RERANK</span>
            <h3>{t('Embedding & reranker')}</h3>
            <p>{settings.reranker_enabled&&settings.reranker_separate?t('Embedding and reranker connect to their own providers.'):t('Both models come from the same provider: one endpoint and key, two model names.')}</p>
          </header>
          <div className="mc-cluster">
            <span className="mc-cluster-label">{t('Connection')}</span>
            <div className="mc-row mc-row-provider">
              <div className="setting-field">
                <span>{t('Provider')}</span>
                <Select width="100%" value={settings.embedding_provider} getPopupContainer={getPopupContainer} onChange={v=>update('embedding_provider',String(v))} aria-label={t('Provider')}>
                  <Select.Option value="openai-compatible">OpenAI-compatible</Select.Option>
                  <Select.Option value="ollama">Ollama</Select.Option>
                </Select>
              </div>
              <Setting label={t('Service URL')}><input value={settings.embedding_url} onChange={e=>update('embedding_url',e.target.value)} placeholder="https://api.voyageai.com/v1"/></Setting>
            </div>
            <ApiKeysField masked={settings.embedding_api_key_masked||''} value={settings.embedding_api_key} dirty={embedKeyDirty} onChange={(v,dirty)=>{setEmbedKeyDirty(dirty);update('embedding_api_key',v)}}/>
          </div>
          <div className="mc-cluster">
            <span className="mc-cluster-label">{t('Models')}</span>
            <div className="mc-row mc-row-model">
              <Setting label={t('Embedding model')}><input value={settings.embedding_model} onChange={e=>update('embedding_model',e.target.value)} placeholder="voyage-code-4"/></Setting>
              <Setting label={t('Dimensions')}><input type="number" min="128" max="8192" value={settings.embedding_dimensions||''} placeholder={t('Model default')} onChange={e=>update('embedding_dimensions',Number(e.target.value)||0)}/></Setting>
            </div>
            {settings.embedding_provider!=='ollama'&&<div className="mc-feature">
              <div className="mc-feature-head">
                <div>
                  <strong>{t('Distinguish query & document (input_type)')}</strong>
                  <small>{t('Tell the model whether each input is a search query or code document. Enable for Voyage AI, Canto, etc.; keep off for standard OpenAI endpoints.')}</small>
                </div>
                <label className="toggle"><input type="checkbox" checked={settings.embedding_input_type} onChange={e=>update('embedding_input_type',e.target.checked)}/><span/></label>
              </div>
              {settings.embedding_dimensions>0&&<div className="mc-subfeature">
                <div className="setting-field">
                  <span>{t('Dimensions field')}</span>
                  <Select width="100%" value={settings.embedding_dimensions_field||'dimensions'} getPopupContainer={getPopupContainer} onChange={v=>update('embedding_dimensions_field',String(v))} aria-label={t('Dimensions field')}>
                    <Select.Option value="dimensions">dimensions ({t('Standard OpenAI')})</Select.Option>
                    <Select.Option value="output_dimension">output_dimension ({t('Voyage AI')})</Select.Option>
                  </Select>
                </div>
              </div>}
            </div>}
            <div className="mc-feature">
              <div className="mc-feature-head">
                <div>
                  <strong>{t('Reranker')}</strong>
                  <small>{t('Cross-encoder pass over the top candidates.')}</small>
                </div>
                <label className="toggle"><input type="checkbox" checked={settings.reranker_enabled} onChange={e=>update('reranker_enabled',e.target.checked)}/><span/></label>
              </div>
              {settings.reranker_enabled&&<div className="mc-row mc-row-model">
                <Setting label={t('Reranker model')}><input value={settings.reranker_model} onChange={e=>update('reranker_model',e.target.value)} placeholder="rerank-2.5"/></Setting>
                <Setting label={t('Reranker Top-K')}><input type="number" min="1" max="200" value={settings.reranker_top_k} onChange={e=>update('reranker_top_k',Number(e.target.value)||0)}/></Setting>
              </div>}
              {settings.reranker_enabled&&<div className="mc-subfeature">
                <div className="mc-feature-head">
                  <div>
                    <strong>{t('Separate reranker service')}</strong>
                    <small>{settings.reranker_separate?t('Reranking uses the endpoint and keys below; the embedding keys are never sent there.'):t('Off: reranking uses the embedding service URL and API keys above.')}</small>
                  </div>
                  <label className="toggle"><input type="checkbox" checked={settings.reranker_separate} onChange={e=>update('reranker_separate',e.target.checked)}/><span/></label>
                </div>
                {settings.reranker_separate&&<>
                  <div className="setting-field">
                    <span>{t('Reranker service URL')}</span>
                    <input value={settings.reranker_url} onChange={e=>update('reranker_url',e.target.value)} placeholder="https://api.jina.ai/v1"/>
                    <small className="setting-hint">{t('Jina/Cohere-compatible endpoint; /rerank is appended automatically.')}</small>
                  </div>
                  <ApiKeysField masked={settings.reranker_api_key_masked||''} value={settings.reranker_api_key} dirty={rerankKeyDirty} onChange={(v,dirty)=>{setRerankKeyDirty(dirty);update('reranker_api_key',v)}}/>
                </>}
              </div>}
            </div>
          </div>
          <ModelTest target="semantic" settings={settings}/>
        </section>
        <section className="model-card model-card-language">
          <header className="model-card-head">
            <span className="mc-eyebrow">LANGUAGE · ENHANCE + SUMMARY</span>
            <h3>{t('Enhancer & summaries')}</h3>
            <p>{t('Chat models from one provider: prompt enhancement, broad-query decomposition and chunk summaries.')}</p>
          </header>
          <div className="mc-cluster">
            <span className="mc-cluster-label">{t('Connection')}</span>
            <div className="mc-row mc-row-provider">
              <div className="setting-field">
                <span>{t('Provider')}</span>
                <Select width="100%" value={settings.enhancer_provider} getPopupContainer={getPopupContainer} onChange={v=>update('enhancer_provider',String(v))} aria-label={t('Provider')}>
                  <Select.Option value="openai-compatible">OpenAI-compatible</Select.Option>
                  <Select.Option value="ollama">Ollama</Select.Option>
                </Select>
              </div>
              <Setting label={t('Service URL')}><input value={settings.enhancer_url} onChange={e=>update('enhancer_url',e.target.value)} placeholder="https://api.siliconflow.cn/v1"/></Setting>
            </div>
            <ApiKeysField masked={settings.enhancer_api_key_masked||''} value={settings.enhancer_api_key} dirty={enhancerKeyDirty} onChange={(v,dirty)=>{setEnhancerKeyDirty(dirty);update('enhancer_api_key',v)}}/>
            {/* OpenRouter fronts many upstream providers for one model; the
                listed slugs are tried first, in order, before its own routing. */}
            {settings.enhancer_url.includes('openrouter')&&<ProviderTagsField value={settings.enhancer_providers??[]} onChange={v=>update('enhancer_providers',v)}/>}
          </div>
          <div className="mc-cluster">
            <span className="mc-cluster-label">{t('Models')}</span>
            <Setting label={t('Enhancer model')}><input value={settings.enhancer_model} onChange={e=>update('enhancer_model',e.target.value)} placeholder="Qwen/Qwen3.5-9B"/></Setting>
            {/* The built-in reasoning selector is specific to OpenRouter. */}
            {settings.enhancer_url.includes('openrouter')&&<div className="mc-row mc-row-model">
              <div className="setting-field">
                <span>{t('Enhancer reasoning effort')}</span>
                <Select width="100%" value={settings.enhancer_reasoning_effort||'auto'} getPopupContainer={getPopupContainer} onChange={v=>update('enhancer_reasoning_effort',v==='auto'?'':String(v))} aria-label={t('Enhancer reasoning effort')}>
                  <Select.Option value="auto">{t('Auto (off when allowed)')}</Select.Option>
                  <Select.Option value="minimal">minimal</Select.Option>
                  <Select.Option value="low">low</Select.Option>
                  <Select.Option value="medium">medium</Select.Option>
                  <Select.Option value="high">high</Select.Option>
                </Select>
              </div>
              <Setting label={t('Reasoning tokens')}><input type="number" min="0" max="8192" value={settings.enhancer_reasoning_tokens??1536} onChange={e=>update('enhancer_reasoning_tokens',Number(e.target.value)||0)}/></Setting>
            </div>}
            <div className="mc-row mc-row-model">
              <Setting label={t('Summary model')}><input value={settings.summary_model} onChange={e=>update('summary_model',e.target.value)} placeholder="Qwen/Qwen3-8B"/></Setting>
              <Setting label={t('Summary budget')}><input type="number" min="0" max="500" value={settings.summary_budget} onChange={e=>update('summary_budget',Number(e.target.value)||0)}/></Setting>
            </div>
            <details className="mc-overrides" open={overridesOpen??!!(settings.enhancer_overrides||settings.query_overrides||settings.summary_overrides)}
              onToggle={e=>setOverridesOpen(e.currentTarget.open)}>
              <summary>
                <ChevronDown size={14} className="mc-overrides-chevron" aria-hidden="true"/>
                <span>{t('Advanced parameter overrides')}</span>
              </summary>
              <div className="mc-overrides-body">
                <p className="mc-overrides-note">{t('Each field is merged into the requests of its own calls: prompt enhancement, search helpers (query expansion and question splitting), or summaries.')}</p>
                {settings.enhancer_url.includes('openrouter')&&<p className="mc-overrides-note">{t('JSON thinking parameters take priority over the OpenRouter options above.')}</p>}
                <ParameterOverrides label={t('Enhancer parameter overrides')} value={settings.enhancer_overrides}
                  example='{"reasoning_effort":"none"}' onChange={v=>update('enhancer_overrides',v)}/>
                <ParameterOverrides label={t('Search helper parameter overrides')} value={settings.query_overrides}
                  example='{"reasoning":{"effort":"low"},"max_tokens":1024}' onChange={v=>update('query_overrides',v)}/>
                <ParameterOverrides label={t('Summary parameter overrides')} value={settings.summary_overrides}
                  example='{"enable_thinking":false}' onChange={v=>update('summary_overrides',v)}/>
                <div className="mc-overrides-notes">
                  <p className="mc-overrides-note">{t('Overriding token limits changes the default output length and can truncate prompts, expansions or summaries.')}</p>
                  <p className="mc-overrides-note">{t('Each JSON object can use up to 4096 bytes. Use null to remove a field or leave blank to reset. Keep API keys out of these fields.')}</p>
                </div>
              </div>
            </details>
          </div>
          <ModelTest target="language" settings={settings}/>
        </section>
      </div>
      <div className="mc-feature coarse-panel">
        <div className="mc-feature-head coarse-head">
          <div>
            <strong>{t('Vector coarse search')}</strong>
            <small>{t('Shortlist nearest chunks with 1-bit vector sketches before exact cosine scoring to speed up large repositories.')}</small>
          </div>
          <div className="coarse-controls">
            <div className="setting-field">
              <span>{t('Mode')}</span>
              <Select width="100%" value={settings.vector_coarse_mode||'on'} getPopupContainer={getPopupContainer} onChange={v=>update('vector_coarse_mode',String(v))} aria-label={t('Mode')}>
                <Select.Option value="on">{t('Enabled (default)')}</Select.Option>
                <Select.Option value="shadow">{t('Shadow (log only)')}</Select.Option>
                <Select.Option value="off">{t('Disabled')}</Select.Option>
              </Select>
            </div>
            {(settings.vector_coarse_mode||'on')!=='off'&&<Setting label={t('Coarse candidates (N)')}>
              <input type="number" min="200" max="20000" value={settings.vector_coarse_n||''} placeholder="1000" onChange={e=>update('vector_coarse_n',Number(e.target.value)||0)}/>
            </Setting>}
          </div>
        </div>
      </div>
      <div className="mc-feature rrf-panel">
        <div className="mc-feature-head rrf-head">
          <div>
            <strong>{t('RRF fusion weights')}</strong>
            <small>{t('Relative weights for combining the three recall paths during Reciprocal Rank Fusion (default 1:1:1). Changes apply to future searches without reindexing.')}</small>
          </div>
          <Button auto scale={0.7} ghost disabled={busy||isDefaultRRF} onClick={resetRRFWeights}>{t('Reset to 1:1:1')}</Button>
        </div>
        <div className="rrf-grid">
          {([
            ['lexical','path-lex','BM25 lexical'],
            ['structural','path-str','Code structure'],
            ['semantic','path-sem','Vector semantic'],
          ] as const).map(([key,color,label])=><label key={key} className="setting-field">
            <span className="rrf-label"><i className={`score-dot ${color}`} aria-hidden="true"/>{t(label)}</span>
            <input type="text" inputMode="decimal" spellCheck={false} autoComplete="off" disabled={busy}
              aria-invalid={rrfValidation.invalidKeys[key]} placeholder="1"
              value={activeRrfDraft[key]} onChange={e=>updateRRF(key,e.target.value)}/>
          </label>)}
        </div>
        {rrfValidation.error&&<small role="alert" className="form-error rrf-error">{t(rrfValidation.error)}</small>}
      </div>
      {error&&<p className="form-error">{error}</p>}
      <div className="settings-actions">{saved&&<span>{t('Configuration saved')}</span>}<Button auto type="secondary" loading={busy} disabled={!rrfValidation.ok} onClick={save}>{t('Save configuration')}</Button></div>
    </Panel>
    </div>
    <ConfigRevisionsPanel version={settings.version||''} onApplied={next=>{
      setSettings(next);setRrfDraft(null)
      setEmbedKeyDirty(false);setEnhancerKeyDirty(false);setRerankKeyDirty(false)
      setSaved(false);setError('')
    }}/>
  </>
}
// SystemSwitches holds the system-level switches, each persisted to
// system_settings immediately on toggle: registration (gates email signup and
// first-time LinuxDo account creation) and CI projects (gates creating them).
type SwitchKey='registration_enabled'|'ci_projects_enabled'
function SystemSwitches(){
  const {t}=useI18n()
  const [settings,setSettings]=useState<SystemSettings|null>(null)
  const [busy,setBusy]=useState(false)
  const [saved,setSaved]=useState<SwitchKey|null>(null)
  const [error,setError]=useState<{key:SwitchKey|null;text:string}|null>(null)
  const aliveRef=useRef(true)
  useEffect(()=>{aliveRef.current=true;api<SystemSettings>('/api/v1/admin/settings/system').then(v=>{if(aliveRef.current)setSettings(v)}).catch(e=>{if(aliveRef.current)setError({key:null,text:(e as Error).message})});return()=>{aliveRef.current=false}},[])
  const toggle=async(key:SwitchKey,next:boolean)=>{
    if(!settings||busy)return
    const previous=settings
    // Optimistic, but one PATCH at a time (the switch is disabled while it
    // runs) so a rollback can never undo a later toggle.
    setSettings({...settings,[key]:next});setSaved(null);setError(null);setBusy(true)
    try{
      const updated=await api<SystemSettings>('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody({[key]:next})})
      if(aliveRef.current){setSettings(updated);setSaved(key)}
    }catch(e){
      if(aliveRef.current){setError({key,text:(e as Error).message});setSettings(previous)}
    }finally{
      if(aliveRef.current)setBusy(false)
    }
  }
  const feedback=(key:SwitchKey)=><>
    {error&&(error.key===key||(error.key===null&&key==='registration_enabled'))&&<p className="form-error">{error.text}</p>}
    {saved===key&&<div className="settings-actions"><span>{t('Configuration saved')}</span></div>}
  </>
  return <div className="account-columns"><Panel title={t('Registration')}>
    <p className="settings-intro">{t('Gates email signup and first-time LinuxDo account creation; existing accounts keep signing in.')}</p>
    {settings?<Setting label={t('Allow self-service signup')}><label className="toggle"><input type="checkbox" checked={settings.registration_enabled} disabled={busy} onChange={e=>toggle('registration_enabled',e.target.checked)}/><span/></label></Setting>:!error&&<Loading/>}
    {settings&&settings.registration_enabled&&!settings.smtp_configured&&<p className="form-error">{t('SMTP is not configured — the email signup entry stays hidden until it is.')}</p>}
    {feedback('registration_enabled')}
  </Panel>
  <Panel title={t('Cloud projects')} actions={<span className="exp-badge">{t('Experimental')}</span>}>
    <p className="settings-intro">{t('Experimental feature: lets users create cloud projects (push sync and remote Git sync) for agents to query over HTTP. Turning it off only blocks creating new ones; existing projects keep syncing and serving retrieval.')}</p>
    {settings?<Setting label={t('Allow creating cloud projects')}><label className="toggle"><input type="checkbox" checked={settings.ci_projects_enabled} disabled={busy} onChange={e=>toggle('ci_projects_enabled',e.target.checked)}/><span/></label></Setting>:!error&&<Loading/>}
    {feedback('ci_projects_enabled')}
  </Panel></div>
}

// ApiKeysField shows server-masked key previews when credentials are stored
// and never fetches or reveals stored plaintext keys in the DOM. Admins click
// Replace or Clear to modify credentials, or Cancel to keep the stored values.
function ApiKeysField({masked,value,dirty,onChange}:{masked:string;value:string;dirty:boolean;onChange:(v:string,dirty:boolean)=>void}){
  const {t}=useI18n()
  const inputRef=useRef<HTMLTextAreaElement>(null)
  const hasStored=masked.trim()!==''
  const locked=hasStored&&!dirty
  const unlock=()=>{onChange('',true);window.requestAnimationFrame(()=>inputRef.current?.focus())}
  return <div className="setting-field">
    <span className="setting-field-head">{t('API keys')}
      {locked&&<button type="button" className="icon-toggle" onClick={unlock}>{t('Replace')}</button>}
      {hasStored&&dirty&&<button type="button" className="icon-toggle" onClick={()=>onChange('',false)}>{t('Keep existing')}</button>}
    </span>
    <textarea ref={inputRef} className="api-keys-input" rows={2} autoComplete="off" spellCheck={false}
      value={locked?masked:value} readOnly={locked}
      onChange={e=>onChange(e.target.value,true)}
      placeholder={dirty&&hasStored?t('Leave empty and save to clear stored keys, or enter new keys (one per line)'):t('One per line; multiple keys are load-balanced')}/>
  </div>
}

// ProviderTagsField edits the ordered OpenRouter provider slug list: Enter or
// comma commits a tag, Backspace on an empty input removes the last one.
function ProviderTagsField({value,onChange}:{value:string[];onChange:(v:string[])=>void}){
  const {t}=useI18n()
  const [draft,setDraft]=useState('')
  const commit=()=>{
    const added=draft.split(/[\s,]+/).map(v=>v.trim()).filter(v=>v&&!value.includes(v))
    if(added.length)onChange([...value,...added])
    setDraft('')
  }
  return <div className="setting-field">
    <span>{t('OpenRouter providers')}</span>
    <div className="tag-input">
      {value.map((p,i)=><span key={p} className="tag-chip"><em>{i+1}</em>{p}<button type="button" onClick={()=>onChange(value.filter(v=>v!==p))} aria-label={t('Remove')}><X size={11}/></button></span>)}
      <input value={draft} onChange={e=>setDraft(e.target.value)} onBlur={commit}
        onKeyDown={e=>{
          if(e.key==='Enter'||e.key===','){e.preventDefault();commit()}
          else if(e.key==='Backspace'&&!draft&&value.length)onChange(value.slice(0,-1))
        }}
        placeholder={value.length?'':'deepinfra, together, …'}/>
    </div>
    <small className="setting-hint">{t('Provider slugs tried first, in order; OpenRouter falls back to its own routing if all are unavailable. Leave empty for default routing.')}</small>
  </div>
}

// ModelTest probes one card's current (possibly unsaved) form values against
// the live provider. Results are dropped whenever the form changes so a stale
// pass never vouches for edited values; the sequence number also drops a test
// still in flight when the form changed, instead of letting it land late.
function ModelTest({target,settings}:{target:'semantic'|'language';settings:RetrievalSettings}){
  const {t}=useI18n()
  const [busy,setBusy]=useState(false)
  const [result,setResult]=useState<ModelTestResult|null>(null)
  const [error,setError]=useState('')
  const seq=useRef(0)
  useEffect(()=>{seq.current++;setResult(null);setError('');setBusy(false)},[settings])
  useEffect(()=>()=>{seq.current++},[])
  const run=async()=>{
    const id=++seq.current
    setBusy(true);setResult(null);setError('')
    try{const v=await api<ModelTestResult>('/api/v1/admin/settings/retrieval/test',{method:'POST',...jsonBody({target,settings})});if(id===seq.current)setResult(v)}
    catch(e){if(id===seq.current)setError((e as Error).message)}
    finally{if(id===seq.current)setBusy(false)}
  }
  const label:Record<string,string>={embedding:t('Embedding model'),reranker:t('Reranker model'),enhancer:t('Enhancer model'),expansion:t('Query expansion'),decompose:t('Question splitting'),summary:t('Summary model')}
  return <div className="mc-test">
    <div className="mc-test-head">
      <small>{t('Tests the values in this card before saving.')}</small>
      <Button auto scale={0.7} loading={busy} disabled={target==='language'&&invalidOverrides(settings)} onClick={run}>{t('Test connection')}</Button>
    </div>
    {error&&<p className="form-error">{error}</p>}
    {result&&<ul className="mc-test-results">
      {result.checks.map(c=><li key={c.name} className={c.ok?'ok':'bad'}>
        {c.ok?<CheckInCircle size={14}/>:<XCircle size={14}/>}
        <div>
          <strong>{label[c.name]??c.name}</strong><code>{c.model||'—'}</code>{c.ms>0&&<span className="mc-test-ms">{c.ms} ms</span>}
          <p>{c.detail}</p>
        </div>
      </li>)}
    </ul>}
  </div>
}
