import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { Filter, GitMerge } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ConfigRevision, RetrievalSettings, SystemSettings } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { SettingRow } from '../components/SettingRow'
import { Segmented } from '../components/Segmented'
import { Tabs } from '../components/Tabs'
import { NoticeMenu } from '../components/NoticeMenu'
import { ConfirmModal } from '../components/ConfirmModal'
import { useCompany } from '../components/Company'
import { keyEditsPayload, type KeyEdits } from '../components/ApiKeysField'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'
import { CompanyPanel, SwitchesPanel, type CompanyDraft } from './settingsGeneral'
import { invalidOverrides, ModelPanels } from './settingsModels'
import { ConfigRevisionsPanel } from './ConfigRevisionsPanel'
import { DEFAULT_RRF_DRAFT, isDefaultRRFWeights, rrfWeightsToDraft, validateRRFWeights, type RRFWeightDraft, type RRFWeightKey } from '../lib/rrfWeights'

type Tab='general'|'models'|'tuning'|'history'
type FieldKey=keyof CompanyDraft|Exclude<keyof RetrievalSettings,'version'|'updated_at'|'rrf_weights'|'embedding_api_keys'|'reranker_api_keys'|'enhancer_api_keys'>|`rrf_${RRFWeightKey}`
// Every field the save bar covers: where it lives and what the bar calls it.
const FIELDS:Record<FieldKey,[Tab,string]>={
  company_name:['general','Company name'],
  company_icon:['general','Company icon'],
  embedding_provider:['models','Embedding provider'],
  embedding_url:['models','Embedding service URL'],
  embedding_api_key:['models','Embedding API key'],
  embedding_model:['models','Embedding model'],
  embedding_dimensions:['models','Dimensions'],
  embedding_input_type:['models','input_type'],
  embedding_dimensions_field:['models','Dimensions field'],
  reranker_enabled:['models','Reranking switch'],
  reranker_separate:['models','Reranker connection'],
  reranker_url:['models','Reranker service URL'],
  reranker_api_key:['models','Reranker API key'],
  reranker_model:['models','Reranker model'],
  reranker_top_k:['models','Reranker Top-K'],
  enhancer_provider:['models','Language model provider'],
  enhancer_url:['models','Language model service URL'],
  enhancer_api_key:['models','Language model API key'],
  enhancer_providers:['models','OpenRouter providers'],
  enhancer_model:['models','Enhancer model'],
  enhancer_reasoning_effort:['models','Enhancer reasoning effort'],
  enhancer_reasoning_tokens:['models','Reasoning tokens'],
  summary_model:['models','Summary model'],
  summary_budget:['models','Summary budget'],
  enhancer_overrides:['models','Enhancer parameter overrides'],
  query_overrides:['models','Search helper parameter overrides'],
  summary_overrides:['models','Summary parameter overrides'],
  rrf_lexical:['tuning','Lexical weight'],
  rrf_structural:['tuning','Structural weight'],
  rrf_semantic:['tuning','Semantic weight'],
  vector_coarse_mode:['tuning','Coarse search mode'],
  vector_coarse_n:['tuning','Coarse candidates (N)'],
}
const KEYS=Object.keys(FIELDS) as FieldKey[]
const API_KEYS=['embedding_api_key','reranker_api_key','enhancer_api_key'] as const
const RRF_PATHS=[['lexical','var(--c3)','BM25 lexical'],['structural','var(--c2)','Code structure'],['semantic','var(--c1)','Vector semantic']] as const
const NAMES_SHOWN=3

// InfrastructurePage edits the system settings in four tabs. Edits from every
// tab collect in one save bar; only the feature switches apply on their own.
// onDirty tells the shell to ask before leaving with unsaved edits.
export function InfrastructurePage({onDirty}:{onDirty:(dirty:boolean)=>void}){
  const {t,language}=useI18n()
  const {setCompany}=useCompany()
  const [tab,setTab]=useState<Tab>('general')
  const system=useResource(()=>api<SystemSettings>('/api/v1/admin/settings/system'),[])
  // The configuration as last saved, which every edit is compared with.
  const [stored,setStored]=useState<RetrievalSettings|null>(null)
  const loaded=useResource(()=>api<RetrievalSettings>('/api/v1/admin/settings/retrieval').then(v=>{setStored(v);return v}),[])
  const settings=loaded.data,setSettings=loaded.setData
  const [companyDraft,setCompanyDraft]=useState<Partial<CompanyDraft>>({})
  // Pending API key changes: the page only holds masked keys, so it sends which
  // ones to remove and what to add, and the server edits the stored list.
  const [keyEdits,setKeyEdits]=useState<KeyEdits>({})
  const [rrfDraft,setRrfDraft]=useState<RRFWeightDraft|null>(null)
  const [pending,setPending]=useState<ConfigRevision[]>([])
  const [busy,setBusy]=useState(false)
  const [saved,setSaved]=useState(false)
  const [error,setError]=useState('')
  const [confirming,setConfirming]=useState(false)

  const weights=rrfDraft??rrfWeightsToDraft(settings?.rrf_weights)
  const storedWeights=rrfWeightsToDraft(stored?.rrf_weights)
  const rrf=validateRRFWeights(weights)
  const company:CompanyDraft|null=system.data&&{company_name:system.data.company_name,company_icon:system.data.company_icon,...companyDraft}
  const changedKeys=keyEditsPayload(keyEdits)
  const isDirty=(key:FieldKey)=>{
    if(key==='company_name'||key==='company_icon')return !!system.data&&company![key]!==system.data[key]
    if(key==='rrf_lexical'||key==='rrf_structural'||key==='rrf_semantic'){const path=key.slice(4) as RRFWeightKey;return rrf.invalidKeys[path]||Number(weights[path])!==Number(storedWeights[path])}
    if(key==='embedding_api_key'||key==='reranker_api_key'||key==='enhancer_api_key')return key in changedKeys
    return !!settings&&!!stored&&JSON.stringify(settings[key])!==JSON.stringify(stored[key])
  }
  const dirtyKeys=KEYS.filter(isDirty),dirty=new Set<string>(dirtyKeys)
  const unsaved=dirtyKeys.length>0

  useEffect(()=>{
    onDirty(unsaved)
    if(!unsaved)return
    const warn=(e:BeforeUnloadEvent)=>{e.preventDefault();e.returnValue=''}
    window.addEventListener('beforeunload',warn)
    return()=>{window.removeEventListener('beforeunload',warn);onDirty(false)}
  // eslint-disable-next-line react-hooks/exhaustive-deps
  },[unsaved])
  useEffect(()=>{if(!saved)return;const timer=window.setTimeout(()=>setSaved(false),4000);return()=>window.clearTimeout(timer)},[saved])

  const open=(next:Tab)=>{setTab(next);document.querySelector('.main')?.scrollTo(0,0)}
  // An edit makes the last save outcome stale: drop the "saved" / error line.
  const edited=()=>{setSaved(false);setError('')}
  const update=<K extends keyof RetrievalSettings>(key:K,value:RetrievalSettings[K])=>{setSettings(current=>current?{...current,[key]:value}:current);edited()}
  const discard=()=>{setSettings(stored);setCompanyDraft({});setKeyEdits({});setRrfDraft(null);edited()}
  // Applying a revision replaces the stored configuration; edits still unsaved
  // on the other tabs stay on top of it.
  const adopt=(next:RetrievalSettings)=>{
    const kept=Object.fromEntries(dirtyKeys.filter(key=>settings&&key in settings&&!(API_KEYS as readonly string[]).includes(key)).map(key=>[key,settings![key as keyof RetrievalSettings]]))
    setSettings({...next,...kept});setStored(next)
    setKeyEdits(current=>Object.fromEntries(API_KEYS.filter(name=>current[name]).map(name=>{
      const ids=(next[`${name}s`]||[]).map(k=>k.id)
      return [name,{...current[name]!,remove:current[name]!.remove.filter(id=>ids.includes(id))}]
    })))
    edited()
  }

  const problem=():[Tab,string]|null=>{
    if(!settings)return null
    if(invalidOverrides(settings))return ['models','Enter a JSON object of up to 4096 bytes or leave blank.']
    if(settings.reranker_enabled&&settings.reranker_separate&&!settings.reranker_url.trim())return ['models','A separate reranker needs its own service URL.']
    if((settings.vector_coarse_mode||'on')!=='off'&&coarseOutOfRange(settings))return ['tuning','Coarse candidates (N) must be between 200 and 20000.']
    if(!rrf.ok)return ['tuning',rrf.error]
    return null
  }
  const save=async(confirmed=false)=>{
    if(busy)return
    const companyChanged=dirty.has('company_name')||dirty.has('company_icon')
    const retrievalChanged=dirtyKeys.some(key=>FIELDS[key][0]!=='general')
    const wrong=retrievalChanged?problem():null
    if(wrong){if(tab!==wrong[0])open(wrong[0]);setSaved(false);setError(t(wrong[1]));return}
    if(!confirmed&&(dirty.has('embedding_model')||dirty.has('embedding_dimensions'))){setConfirming(true);return}
    setConfirming(false);setBusy(true);edited()
    try{
      if(companyChanged){
        const next=await api<SystemSettings>('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody(company)})
        system.setData(next);setCompanyDraft({});setCompany({name:next.company_name,icon:next.company_icon})
      }
      if(retrievalChanged&&settings){
        const payload:Record<string,unknown>={...settings,rrf_weights:rrf.weights}
        if(settings.vector_coarse_mode==='off'&&coarseOutOfRange(settings))delete payload.vector_coarse_n
        // Always blank here; sending them would clear the stored keys.
        for(const name of API_KEYS)delete payload[name]
        payload.key_edits=changedKeys
        const next=await api<RetrievalSettings>('/api/v1/admin/settings/retrieval',{method:'PATCH',...jsonBody(payload)})
        setSettings(next);setStored(next);setRrfDraft(null);setKeyEdits({})
      }
      setSaved(true)
    }catch(e){setError(t((e as Error).message))}
    finally{setBusy(false)}
  }

  if(!settings||!stored)return loaded.error?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>
  const comma=language==='zh'?'、':', '
  const names=dirtyKeys.slice(0,NAMES_SHOWN).map(key=>t(FIELDS[key][1])).join(comma)
  const total=RRF_PATHS.reduce((sum,[path])=>sum+(rrf.weights?.[path]||0),0)
  const mode=settings.vector_coarse_mode||'on'
  const item=(key:Tab,label:string,count?:number)=>({key,label:t(label),count,dot:dirtyKeys.some(k=>FIELDS[k][0]===key)?t('Unsaved changes'):undefined})
  return <>
    <PageHeader title={t('System settings')}
      actions={tab!=='history'&&pending.length>0&&<NoticeMenu label={t('{n} to confirm',{n:pending.length})} items={pending.map(r=>{
        const changes=Object.entries(r.changes||{}),fields=[...changes.map(([name])=>name),...(r.keys_changed||[])]
        const only=fields.length===1&&fields[0]!=='rrf_weights'?changes[0]?.[1]:undefined
        return {key:String(r.id),tone:'warn' as const,title:t('Agent proposes changing {names}',{names:fields.slice(0,NAMES_SHOWN).map(name=>name==='rrf_weights'?t('RRF fusion weights'):name in FIELDS?t(FIELDS[name as FieldKey][1]):name).join(comma)}),
          text:only?t('{from} → {to}. Takes effect once confirmed.',{from:only.from||t('(empty)'),to:only.to||t('(empty)')}):t('Takes effect once confirmed.'),action:t('View'),onAction:()=>open('history')}
      })}/>}
      tabs={<Tabs value={tab} label={t('System settings')} onChange={open} items={[item('general','General'),item('models','Model services'),item('tuning','Search tuning'),item('history','Change history',pending.length)]}/>}/>
    <div className={`settings-column ${tab}`}>
      {tab==='general'&&(!system.data||!company?system.error?<LoadError error={system.error} onRetry={system.reload}/>:<Loading/>:<>
        <CompanyPanel value={company} changed={key=>dirty.has(key)} onChange={patch=>{setCompanyDraft(current=>({...current,...patch}));edited()}}/>
        <SwitchesPanel settings={system.data} onChange={system.setData}/>
      </>)}
      {tab==='models'&&<ModelPanels settings={settings} stored={stored} keyEdits={keyEdits} dirty={dirty} update={update} onKeyEdit={(name,edit)=>{setKeyEdits(current=>({...current,[name]:edit}));edited()}}/>}
      {tab==='tuning'&&<>
        <Panel title={t('RRF fusion weights')} icon={GitMerge} sub={t('A higher weight ranks that path’s results higher. Applies to new searches without reindexing.')} flush
          actions={<Button auto scale={.7} disabled={busy||isDefaultRRFWeights(weights)} onClick={()=>{setRrfDraft({...DEFAULT_RRF_DRAFT});edited()}}>{t('Reset to 1:1:1')}</Button>}>
          {RRF_PATHS.map(([path,color,label])=><SettingRow key={path} label={<><i className="usage-dot" style={{background:color}}/>{t(label)}</>} changed={dirty.has(`rrf_${path}`)}>
            <div className="weight-field">
              <input className="setting-input short" type="text" inputMode="decimal" spellCheck={false} autoComplete="off" disabled={busy} aria-label={t(label)} aria-invalid={rrf.invalidKeys[path]} placeholder="1"
                value={weights[path]} onChange={e=>{const value=e.target.value;setRrfDraft(current=>({...(current??rrfWeightsToDraft(settings.rrf_weights)),[path]:value}));edited()}}/>
              {rrf.weights&&<small>{t('{p}% of total',{p:Math.round(rrf.weights[path]/total*100)})}</small>}
            </div>
          </SettingRow>)}
          {rrf.error&&<div className="setting-notes"><p role="alert" className="form-error">{t(rrf.error)}</p></div>}
        </Panel>
        <Panel title={t('Vector coarse search')} icon={Filter} sub={t('Shortlists the closest fragments before exact scoring, which speeds up large repositories.')} flush>
          <SettingRow label={t('Mode')} hint={t('Shadow mode only writes logs and does not affect results.')} changed={dirty.has('vector_coarse_mode')}>
            <Segmented large value={mode} label={t('Mode')} onChange={v=>update('vector_coarse_mode',v)} options={[['on',t('Enabled')],['shadow',t('Shadow mode')],['off',t('Off')]] as const}/>
          </SettingRow>
          {mode!=='off'&&<SettingRow label={t('Coarse candidates (N)')} hint={t('Range: 200–20000.')} changed={dirty.has('vector_coarse_n')}>
            <input className="setting-input short" type="number" min="200" max="20000" aria-label={t('Coarse candidates (N)')} value={settings.vector_coarse_n||''} placeholder="1000" onChange={e=>update('vector_coarse_n',Number(e.target.value)||0)}/>
          </SettingRow>}
        </Panel>
      </>}
      {/* Mounted on every tab: its pending proposals drive the badge above. */}
      <div hidden={tab!=='history'}><ConfigRevisionsPanel version={settings.version||''} onApplied={adopt} onPending={setPending}/></div>
    </div>
    {(unsaved||saved)&&<div className="save-bar" role="region" aria-label={t('Unsaved changes')}><div>
      {unsaved?<p><strong>{t('{n} unsaved',{n:dirtyKeys.length})}</strong><span>{dirtyKeys.length>NAMES_SHOWN?t('{names} and more',{names}):names}</span>{error&&<em role="alert">{error}</em>}</p>
        :<p role="status" className="ok">{t('Configuration saved')}</p>}
      {unsaved&&<><Button auto scale={.7} disabled={busy} onClick={discard}>{t('Discard changes')}</Button><Button auto scale={.7} type="secondary" loading={busy} onClick={()=>void save()}>{t('Save configuration')}</Button></>}
    </div></div>}
    {confirming&&<ConfirmModal title={t('Re-embed every project?')} text={t('The embedding model or its dimensions have changed. Saving re-embeds every project, which takes time and incurs API usage.')}
      confirmLabel={t('Save and re-embed')} onCancel={()=>setConfirming(false)} onConfirm={()=>void save(true)}/>}
  </>
}
const coarseOutOfRange=(s:RetrievalSettings)=>s.vector_coarse_n<200||s.vector_coarse_n>20000
