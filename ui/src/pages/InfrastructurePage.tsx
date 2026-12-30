import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { Filter, GitMerge } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { ConfigRevision, LinuxDoSettings, OAuthSettings, RetrievalSettings, SystemSettings } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { SettingRow, Toggle } from '../components/SettingRow'
import { Tabs } from '../components/Tabs'
import { NoticeMenu } from '../components/NoticeMenu'
import { ConfirmModal } from '../components/ConfirmModal'
import { useSite } from '../components/Site'
import { keyEditsPayload, type KeyEdits } from '../components/ApiKeysField'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'
import { CompanyPanel, LinksPanel, SwitchesPanel, type SiteDraft } from './settingsGeneral'
import { LinuxDoPanel, OAuthPanels, SignupPanel, type LinuxDoDraft, type OAuthDraft } from './settingsAuth'
import { NotifyPanels } from './settingsNotify'
import { invalidOverrides, ModelPanels } from './settingsModels'
import { ConfigRevisionsPanel } from './ConfigRevisionsPanel'
import { DEFAULT_RRF_DRAFT, isDefaultRRFWeights, rrfWeightsToDraft, validateRRFWeights, type RRFWeightDraft, type RRFWeightKey } from '../lib/rrfWeights'

type Tab='general'|'auth'|'models'|'tuning'|'notify'|'history'
type FieldKey=keyof SiteDraft|`linuxdo_${Exclude<keyof LinuxDoDraft,'client_secret_set'|'redirect_uri'>}`|`oauth_${Exclude<keyof OAuthDraft,'client_secret_set'|'redirect_uri'>}`|Exclude<keyof RetrievalSettings,'version'|'updated_at'|'rrf_weights'|'embedding_api_keys'|'reranker_api_keys'|'enhancer_api_keys'>|`rrf_${RRFWeightKey}`
// Every field the save bar covers: where it lives and what the bar calls it.
const FIELDS:Record<FieldKey,[Tab,string]>={
  company_name:['general','Company name'],
  company_icon:['general','Company icon'],
  docs_url:['general','Documentation URL'],
  ecosystem_url:['general','Ecosystem plugins URL'],
  github_url:['general','GitHub URL'],
  signup_email_domains:['auth','Allowed email domains'],
  linuxdo_enabled:['auth','Enable LinuxDo login'],
  linuxdo_client_id:['auth','LinuxDo Client ID'],
  linuxdo_client_secret:['auth','LinuxDo Client Secret'],
  oauth_enabled:['auth','Enable OAuth2 login'],
  oauth_name:['auth','Login name'],
  oauth_client_id:['auth','Client ID'],
  oauth_client_secret:['auth','Client Secret'],
  oauth_auth_style:['auth','Client authentication'],
  oauth_auto_create:['auth','Create accounts automatically'],
  oauth_authorize_url:['auth','Authorization URL'],
  oauth_token_url:['auth','Token URL'],
  oauth_userinfo_url:['auth','User info URL'],
  oauth_scopes:['auth','Scope'],
  oauth_id_field:['auth','User ID field'],
  oauth_username_field:['auth','Username field'],
  oauth_email_field:['auth','Email field'],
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
  vector_coarse_mode:['tuning','Vector coarse search'],
  vector_coarse_n:['tuning','Coarse candidates (N)'],
  query_expansion:['tuning','Query expansion'],
  query_decompose:['tuning','Broad question splitting'],
}
const KEYS=Object.keys(FIELDS) as FieldKey[]
// The fields stored with the site settings rather than with the login service.
const isSiteField=(key:FieldKey):key is keyof SiteDraft=>FIELDS[key][0]==='general'||key==='signup_email_domains'
const API_KEYS=['embedding_api_key','reranker_api_key','enhancer_api_key'] as const
const RRF_PATHS=[['lexical','var(--c3)','BM25 lexical'],['structural','var(--c2)','Code structure'],['semantic','var(--c1)','Vector semantic']] as const
const NAMES_SHOWN=3

// InfrastructurePage edits the system settings in six tabs. Edits from every
// tab collect in one save bar; only the feature switches and the notification
// channels apply on their own.
// onDirty tells the shell to ask before leaving with unsaved edits.
export function InfrastructurePage({onDirty}:{onDirty:(dirty:boolean)=>void}){
  const {t,language}=useI18n()
  const {setSite}=useSite()
  const [tab,setTab]=useState<Tab>('general')
  const system=useResource(()=>api<SystemSettings>('/api/v1/admin/settings/system'),[])
  const applySystem=(next:SystemSettings)=>{system.setData(next);setSite(next)}
  const oauth=useResource(()=>api<OAuthSettings>('/api/v1/admin/settings/oauth'),[])
  const linuxdo=useResource(()=>api<LinuxDoSettings>('/api/v1/admin/settings/linuxdo'),[])
  // The configuration as last saved, which every edit is compared with.
  const [stored,setStored]=useState<RetrievalSettings|null>(null)
  const loaded=useResource(()=>api<RetrievalSettings>('/api/v1/admin/settings/retrieval').then(v=>{setStored(v);return v}),[])
  const settings=loaded.data,setSettings=loaded.setData
  const [siteDraft,setSiteDraft]=useState<Partial<SiteDraft>>({})
  const [oauthDraft,setOAuthDraft]=useState<Partial<OAuthDraft>>({})
  const [linuxdoDraft,setLinuxDoDraft]=useState<Partial<LinuxDoDraft>>({})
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
  const changedKeys=keyEditsPayload(keyEdits)
  const isDirty=(key:FieldKey)=>{
    if(isSiteField(key))return !!system.data&&key in siteDraft&&siteDraft[key]!==system.data[key]
    if(key==='oauth_client_secret')return !!oauthDraft.client_secret
    if(key==='linuxdo_client_secret')return !!linuxdoDraft.client_secret
    if(key==='linuxdo_enabled'||key==='linuxdo_client_id'){const field=key.slice(8) as 'enabled'|'client_id';return !!linuxdo.data&&field in linuxdoDraft&&linuxdoDraft[field]!==linuxdo.data[field]}
    if(FIELDS[key][0]==='auth'){const field=key.slice(6) as keyof OAuthSettings;return !!oauth.data&&field in oauthDraft&&oauthDraft[field]!==oauth.data[field]}
    if(key==='rrf_lexical'||key==='rrf_structural'||key==='rrf_semantic'){const path=key.slice(4) as RRFWeightKey;return rrf.invalidKeys[path]||Number(weights[path])!==Number(storedWeights[path])}
    if(key==='embedding_api_key'||key==='reranker_api_key'||key==='enhancer_api_key')return key in changedKeys
    return !!settings&&!!stored&&JSON.stringify(settings[key as keyof RetrievalSettings])!==JSON.stringify(stored[key as keyof RetrievalSettings])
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
  const discard=()=>{setSettings(stored);setSiteDraft({});setLinuxDoDraft({});setOAuthDraft({});setKeyEdits({});setRrfDraft(null);edited()}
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
    if(settings.vector_coarse_mode!=='off'&&coarseOutOfRange(settings))return ['tuning','Coarse candidates (N) must be between 200 and 20000.']
    if(!rrf.ok)return ['tuning',rrf.error]
    return null
  }
  const save=async(confirmed=false)=>{
    if(busy)return
    const changedIn=(...tabs:Tab[])=>dirtyKeys.some(key=>tabs.includes(FIELDS[key][0]))
    const retrievalChanged=changedIn('models','tuning')
    const wrong=retrievalChanged?problem():null
    if(wrong){if(tab!==wrong[0])open(wrong[0]);setSaved(false);setError(t(wrong[1]));return}
    if(!confirmed&&(dirty.has('embedding_model')||dirty.has('embedding_dimensions'))){setConfirming(true);return}
    setConfirming(false);setBusy(true);edited()
    try{
      if(dirtyKeys.some(isSiteField)){
        applySystem(await api<SystemSettings>('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody(siteDraft)}))
        setSiteDraft({})
      }
      if(dirtyKeys.some(key=>key.startsWith('linuxdo_'))){
        linuxdo.setData(await api<LinuxDoSettings>('/api/v1/admin/settings/linuxdo',{method:'PATCH',...jsonBody(linuxdoDraft)}))
        setLinuxDoDraft({})
      }
      if(dirtyKeys.some(key=>key.startsWith('oauth_'))){
        oauth.setData(await api<OAuthSettings>('/api/v1/admin/settings/oauth',{method:'PATCH',...jsonBody(oauthDraft)}))
        setOAuthDraft({})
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
  const label=(name:string)=>name==='rrf_weights'?t('RRF fusion weights'):name in FIELDS?t(FIELDS[name as FieldKey][1]):name
  const names=dirtyKeys.slice(0,NAMES_SHOWN).map(key=>t(FIELDS[key][1])).join(comma)
  const total=RRF_PATHS.reduce((sum,[path])=>sum+(rrf.weights?.[path]||0),0)
  const coarse=settings.vector_coarse_mode!=='off'
  const site={value:{...system.data!,...siteDraft},changed:(key:keyof SiteDraft)=>dirty.has(key),onChange:(patch:Partial<SiteDraft>)=>{setSiteDraft(current=>({...current,...patch}));edited()}}
  const item=(key:Tab,label:string,count?:number)=>({key,label:t(label),count,dot:dirtyKeys.some(k=>FIELDS[k][0]===key)?t('Unsaved changes'):undefined})
  return <>
    <PageHeader title={t('System settings')}
      actions={tab!=='history'&&pending.length>0&&<NoticeMenu label={t('{n} to confirm',{n:pending.length})} items={pending.map(r=>{
        const changes=Object.entries(r.changes||{}),fields=[...changes.map(([name])=>name),...(r.keys_changed||[])]
        const only=fields.length===1&&fields[0]!=='rrf_weights'?changes[0]?.[1]:undefined
        return {key:String(r.id),tone:'warn' as const,title:t('Agent proposes changing {names}',{names:fields.slice(0,NAMES_SHOWN).map(label).join(comma)}),
          text:only?t('{from} → {to}. Takes effect once confirmed.',{from:only.from||t('(empty)'),to:only.to||t('(empty)')}):t('Takes effect once confirmed.'),action:t('View'),onAction:()=>open('history')}
      })}/>}
      tabs={<Tabs value={tab} label={t('System settings')} onChange={open} items={[item('general','General'),item('auth','Login'),item('models','Model services'),item('tuning','Search tuning'),item('notify','Notifications'),item('history','Change history',pending.length)]}/>}/>
    <div className={`settings-column ${tab}`}>
      {tab==='general'&&(!system.data?system.error?<LoadError error={system.error} onRetry={system.reload}/>:<Loading/>:<>
        <CompanyPanel {...site}/><LinksPanel {...site}/>
        <SwitchesPanel settings={system.data} onChange={applySystem}/>
      </>)}
      {tab==='auth'&&system.data&&<SignupPanel {...site}/>}
      {tab==='auth'&&(!linuxdo.data?linuxdo.error?<LoadError error={linuxdo.error} onRetry={linuxdo.reload}/>:<Loading/>
        :<LinuxDoPanel value={{...linuxdo.data,client_secret:'',...linuxdoDraft}} changed={key=>dirty.has(`linuxdo_${key}`)} onChange={patch=>{setLinuxDoDraft(current=>({...current,...patch}));edited()}}/>)}
      {tab==='auth'&&(!oauth.data?oauth.error?<LoadError error={oauth.error} onRetry={oauth.reload}/>:<Loading/>
        :<OAuthPanels value={{...oauth.data,client_secret:'',...oauthDraft}} stored={oauth.data} changed={key=>dirty.has(`oauth_${key}`)} onChange={patch=>{setOAuthDraft(current=>({...current,...patch}));edited()}}/>)}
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
        <Panel title={t('Retrieval strategy')} icon={Filter} sub={t('Trades speed and model calls for coverage. Applies to new searches without reindexing.')} flush>
          <SettingRow inline label={t('Vector coarse search')} hint={t('Shortlists the closest fragments before exact scoring, which speeds up large repositories. Range: 200–20000.')} changed={dirty.has('vector_coarse_mode')||dirty.has('vector_coarse_n')}>
            <div className="switch-field">
              <label><small>{t('Candidates')}</small><input className="setting-input" type="number" min="200" max="20000" disabled={!coarse} aria-label={t('Coarse candidates (N)')} value={settings.vector_coarse_n||''} placeholder="1000" onChange={e=>update('vector_coarse_n',Number(e.target.value)||0)}/></label>
              <Toggle label={t('Vector coarse search')} checked={coarse} onChange={on=>update('vector_coarse_mode',on?'on':'off')}/>
            </div>
          </SettingRow>
          {([['query_expansion','Query expansion','The language model adds code terms to queries written in Chinese and similar languages. Turning it off saves model calls but may miss results for such queries.'],
            ['query_decompose','Broad question splitting','The language model splits overview questions into several searches. Turning it off saves model calls but covers fewer modules.']] as const).map(([key,label,hint])=>
            <SettingRow key={key} inline label={t(label)} hint={t(hint)} changed={dirty.has(key)}><Toggle label={t(label)} checked={settings[key]} onChange={on=>update(key,on)}/></SettingRow>)}
        </Panel>
      </>}
      {tab==='notify'&&<NotifyPanels/>}
      {/* Mounted on every tab: its pending proposals drive the badge above. */}
      <div hidden={tab!=='history'}><ConfigRevisionsPanel version={settings.version||''} label={label} onApplied={adopt} onPending={setPending}/></div>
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
