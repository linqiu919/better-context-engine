import { useEffect, useRef, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { CheckInCircle, X, XCircle } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ModelTestResult, RetrievalSettings, SystemSettings } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Setting } from '../components/Setting'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'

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
  const [embedKeyDirty,setEmbedKeyDirty]=useState(false)
  const [rerankerKeyDirty,setRerankerKeyDirty]=useState(false)
  const [enhancerKeyDirty,setEnhancerKeyDirty]=useState(false)
  // An edit makes the last save outcome stale: drop the "saved" / error line.
  const update=<K extends keyof RetrievalSettings>(key:K,value:RetrievalSettings[K])=>{setSettings(current=>current?{...current,[key]:value}:current);setSaved(false);setError('')}
  const save=async()=>{
    if(!settings)return
    setBusy(true);setSaved(false);setError('')
    try{
      const payload:Record<string,unknown>={...settings}
      delete payload.embedding_api_key
      delete payload.reranker_api_key
      delete payload.enhancer_api_key
      delete payload.embedding_api_key_masked
      delete payload.reranker_api_key_masked
      delete payload.enhancer_api_key_masked
      if(embedKeyDirty)payload.embedding_api_key=settings.embedding_api_key
      if(rerankerKeyDirty)payload.reranker_api_key=settings.reranker_api_key
      if(enhancerKeyDirty)payload.enhancer_api_key=settings.enhancer_api_key
      setSettings(await api<RetrievalSettings>('/api/v1/admin/settings/retrieval',{method:'PATCH',...jsonBody(payload)}))
      setEmbedKeyDirty(false);setRerankerKeyDirty(false);setEnhancerKeyDirty(false)
      setSaved(true)
    }catch(e){setError((e as Error).message)}
    finally{setBusy(false)}
  }
  if(!settings)return loaded.error?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>
  return <>
    <PageHeader title={t('System settings')} description={t('Model endpoints for retrieval plus system-level switches.')}/>
    <RegistrationPanel/>
    <Panel title={t('Retrieval configuration')} meta="ADMIN ONLY">
      <p className="settings-intro">{t('Only administrators can change these values. Changes are persisted and audited.')}</p>
      {/* Two symmetric provider blocks, same field order: provider → URL →
          keys → models. Each block owns its credentials; the old shared-key
          section is gone (the env-level fallback still exists server-side). */}
      {/* Each model role owns its connection, credentials and test button.
          An empty reranker URL keeps the legacy embedding-connection reuse. */}
      <div className="model-cards">
        <section className="model-card model-card-semantic">
          <header className="model-card-head">
            <span className="mc-eyebrow">SEMANTIC · EMBEDDING</span>
            <h3>{t('Embedding model')}</h3>
            <p>{t('Creates vectors for indexing and semantic retrieval.')}</p>
          </header>
          <div className="mc-cluster">
            <span className="mc-cluster-label">{t('Connection')}</span>
            <div className="mc-row mc-row-provider">
              <Setting label={t('Provider')}><select value={settings.embedding_provider} onChange={e=>update('embedding_provider',e.target.value)}><option value="openai-compatible">OpenAI-compatible</option><option value="ollama">Ollama</option></select></Setting>
              <Setting label={t('Service URL')}><input value={settings.embedding_url} onChange={e=>update('embedding_url',e.target.value)} placeholder="https://api.voyageai.com/v1"/></Setting>
            </div>
            <ApiKeysField masked={settings.embedding_api_key_masked||''} value={settings.embedding_api_key} dirty={embedKeyDirty} onChange={(v,dirty)=>{setEmbedKeyDirty(dirty);update('embedding_api_key',v)}}/>
          </div>
          <div className="mc-cluster">
            <span className="mc-cluster-label">{t('Models')}</span>
            <div className="mc-row mc-row-model">
              <Setting label={t('Embedding model')}><input value={settings.embedding_model} onChange={e=>update('embedding_model',e.target.value)} placeholder="voyage-code-4"/></Setting>
              <Setting label={t('Dimensions')}><input type="number" min="128" max="8192" value={settings.embedding_dimensions} onChange={e=>update('embedding_dimensions',Number(e.target.value)||0)}/></Setting>
            </div>
          </div>
          <ModelTest target="embedding" settings={settings}/>
        </section>
        <section className="model-card model-card-semantic">
          <header className="model-card-head">
            <span className="mc-eyebrow">SEMANTIC · RERANK</span>
            <div className="mc-feature-head">
              <h3>{t('Reranker')}</h3>
              <label className="toggle"><input type="checkbox" aria-label={t('Enable reranker')} checked={settings.reranker_enabled} onChange={e=>update('reranker_enabled',e.target.checked)}/><span/></label>
            </div>
            <p>{t('Cross-encoder pass over the top candidates.')}</p>
          </header>
          <fieldset className="mc-fields" disabled={!settings.reranker_enabled}>
            <div className="mc-cluster">
              <span className="mc-cluster-label">{t('Connection')}</span>
              <Setting label={t('Service URL')}><input value={settings.reranker_url} onChange={e=>{update('reranker_url',e.target.value);if(!e.target.value.trim()){update('reranker_api_key','');setRerankerKeyDirty(true)}}} placeholder={t('Leave empty to reuse embedding connection')}/></Setting>
              <small className="setting-hint">{settings.reranker_url.trim()?t('Uses only reranker API keys. Leave keys empty for an anonymous service.'):t('Reuse embedding connection')}{' '}{t('Clearing values restores deployment defaults, when configured.')}</small>
              <ApiKeysField masked={settings.reranker_api_key_masked||''} value={settings.reranker_api_key} dirty={rerankerKeyDirty} disabled={!settings.reranker_url.trim()} onChange={(v,dirty)=>{setRerankerKeyDirty(dirty);update('reranker_api_key',v)}}/>
            </div>
            <div className="mc-cluster">
              <span className="mc-cluster-label">{t('Models')}</span>
              <div className="mc-row mc-row-model">
                <Setting label={t('Reranker model')}><input value={settings.reranker_model} onChange={e=>update('reranker_model',e.target.value)} placeholder="rerank-2.5"/></Setting>
                <Setting label={t('Reranker Top-K')}><input type="number" min="1" max="200" value={settings.reranker_top_k} onChange={e=>update('reranker_top_k',Number(e.target.value)||0)}/></Setting>
              </div>
            </div>
          </fieldset>
          <ModelTest target="reranker" settings={settings} disabled={!settings.reranker_enabled}/>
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
              <Setting label={t('Provider')}><select value={settings.enhancer_provider} onChange={e=>update('enhancer_provider',e.target.value)}><option value="openai-compatible">OpenAI-compatible</option><option value="ollama">Ollama</option></select></Setting>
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
            {/* Thinking applies to prompt enhancement only and is an OpenRouter
                request field; retrieval-path calls always keep it off. */}
            {settings.enhancer_url.includes('openrouter')&&<div className="mc-row mc-row-model">
              <Setting label={t('Enhancer reasoning effort')}><select value={settings.enhancer_reasoning_effort??''} onChange={e=>update('enhancer_reasoning_effort',e.target.value)}><option value="">{t('Auto (off when allowed)')}</option><option value="minimal">minimal</option><option value="low">low</option><option value="medium">medium</option><option value="high">high</option></select></Setting>
              <Setting label={t('Reasoning tokens')}><input type="number" min="0" max="8192" value={settings.enhancer_reasoning_tokens??1536} onChange={e=>update('enhancer_reasoning_tokens',Number(e.target.value)||0)}/></Setting>
            </div>}
            <div className="mc-row mc-row-model">
              <Setting label={t('Summary model')}><input value={settings.summary_model} onChange={e=>update('summary_model',e.target.value)} placeholder="Qwen/Qwen3-8B"/></Setting>
              <Setting label={t('Summary budget')}><input type="number" min="0" max="500" value={settings.summary_budget} onChange={e=>update('summary_budget',Number(e.target.value)||0)}/></Setting>
            </div>
          </div>
          <ModelTest target="language" settings={settings}/>
        </section>
      </div>
      {error&&<p className="form-error">{error}</p>}
      <div className="settings-actions">{saved&&<span>{t('Configuration saved')}</span>}<Button auto type="secondary" loading={busy} onClick={save}>{t('Save configuration')}</Button></div>
    </Panel>
  </>
}
// RegistrationPanel is the system-level registration switch: it persists to
// system_settings immediately on toggle and gates both email signup and
// first-time LinuxDo account creation.
function RegistrationPanel(){
  const {t}=useI18n()
  const [settings,setSettings]=useState<SystemSettings|null>(null)
  const [busy,setBusy]=useState(false)
  const [saved,setSaved]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{let alive=true;api<SystemSettings>('/api/v1/admin/settings/system').then(v=>{if(alive)setSettings(v)}).catch(e=>{if(alive)setError((e as Error).message)});return()=>{alive=false}},[])
  const toggle=async(next:boolean)=>{
    if(!settings||busy)return
    const previous=settings
    // Optimistic, but one PATCH at a time (the switch is disabled while it
    // runs) so a rollback can never undo a later toggle.
    setSettings({...settings,registration_enabled:next});setSaved(false);setError('');setBusy(true)
    try{setSettings(await api<SystemSettings>('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody({registration_enabled:next})}));setSaved(true)}
    catch(e){setError((e as Error).message);setSettings(previous)}
    finally{setBusy(false)}
  }
  return <Panel title={t('Registration')} meta="ADMIN ONLY">
    <p className="settings-intro">{t('Gates email signup and first-time LinuxDo account creation; existing accounts keep signing in.')}</p>
    {settings?<div className="settings-grid">
      <Setting label={t('Allow self-service signup')}><label className="toggle"><input type="checkbox" checked={settings.registration_enabled} disabled={busy} onChange={e=>toggle(e.target.checked)}/><span/></label></Setting>
    </div>:!error&&<Loading/>}
    {settings&&settings.registration_enabled&&!settings.smtp_configured&&<p className="form-error">{t('SMTP is not configured — the email signup entry stays hidden until it is.')}</p>}
    {error&&<p className="form-error">{error}</p>}
    {saved&&<div className="settings-actions"><span>{t('Configuration saved')}</span></div>}
  </Panel>
}

// ApiKeysField shows server-masked key previews when credentials are stored
// and never fetches or reveals stored plaintext keys in the DOM. Admins click
// Replace or Clear to modify credentials, or Cancel to keep the stored values.
function ApiKeysField({masked,value,dirty,disabled=false,onChange}:{masked:string;value:string;dirty:boolean;disabled?:boolean;onChange:(v:string,dirty:boolean)=>void}){
  const {t}=useI18n()
  const inputRef=useRef<HTMLTextAreaElement>(null)
  const hasStored=masked.trim()!==''
  const locked=hasStored&&!dirty
  const unlock=()=>{onChange('',true);window.requestAnimationFrame(()=>inputRef.current?.focus())}
  return <div className="setting-field">
    <span className="setting-field-head">{t('API keys')}
      {locked&&<button type="button" className="icon-toggle" disabled={disabled} onClick={unlock}>{t('Replace')}</button>}
      {hasStored&&dirty&&<button type="button" className="icon-toggle" disabled={disabled} onClick={()=>onChange('',false)}>{t('Keep existing')}</button>}
    </span>
    <textarea ref={inputRef} className="api-keys-input" rows={2} autoComplete="off" spellCheck={false}
      value={locked?masked:value} readOnly={locked} disabled={disabled}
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
function ModelTest({target,settings,disabled=false}:{target:'embedding'|'reranker'|'semantic'|'language';settings:RetrievalSettings;disabled?:boolean}){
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
  const label:Record<string,string>={embedding:t('Embedding model'),reranker:t('Reranker model'),enhancer:t('Enhancer model'),summary:t('Summary model')}
  return <div className="mc-test">
    <div className="mc-test-head">
      <small>{t('Tests the values in this card before saving.')}</small>
      <Button auto scale={0.7} loading={busy} disabled={disabled} onClick={run}>{t('Test connection')}</Button>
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
