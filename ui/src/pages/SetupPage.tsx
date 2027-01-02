import { useEffect, useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { api, type ApiError, jsonBody, setCSRF } from '../api'
import { BrandLogo } from '../BrandLogo'
import { Check, CheckInCircle, Info, User, Users, Warning } from '../icons'
import type { ModelLogSettings, ModelTestResult, RetrievalSettings, SystemSettings } from '../types'
import type { AuthState } from '../nav'
import { useI18n } from '../i18n'
import { FieldError } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { emailDomains, need, needAddress, newPassword, sameAs } from '../lib/checks'
import { ConfirmModal } from '../components/ConfirmModal'
import { LangThemeSwitch } from '../components/LangThemeSwitch'
import { LoadError } from '../components/LoadError'
import { Segmented } from '../components/Segmented'
import { Toggle } from '../components/SettingRow'
import { useSite } from '../components/Site'
import { TextSwap } from '../components/TextSwap'
import { ToolGroup } from '../components/ToolGroup'
import { useCopy } from '../hooks/useCopy'
import { useResource } from '../hooks/useResource'
import { SETUP_NOTES, SETUP_PATH, type SetupNote, type SetupStep, type SetupView } from '../lib/setup'
import { buildMcpConfig, siteBaseUrl } from '../site/mcpConfig'
import { SETTINGS_PATH as LOG_PATH } from './ModelLogModal'
import { TestDetails } from './settingsModels'

const SYSTEM_PATH='/api/v1/admin/settings/system',MODELS_PATH='/api/v1/admin/settings/retrieval'
type Step='password'|SetupStep
const NAMES:Record<Step,string>={password:'Password',usage:'Use',models:'Models',signup:'Members',connect:'Connect',done:'Finish'}
type Data={setup:SetupView;system:SystemSettings;models:RetrievalSettings;log:ModelLogSettings}
const load=():Promise<Data>=>Promise.all([api<SetupView>(SETUP_PATH),api<SystemSettings>(SYSTEM_PATH),api<RetrievalSettings>(MODELS_PATH),api<ModelLogSettings>(LOG_PATH)])
  .then(([setup,system,models,log])=>({setup,system,models,log}))
// What a step gets: the stored settings, how to change the copy of them, and
// how to move on.
type StepProps={data:Data;merge:(change:Partial<Data>)=>void;back?:()=>void;next:()=>void;skip:()=>void}

// SetupPage leads the administrator of a new deployment through what BCE needs
// to be useful: how it is used, the models, who may sign up and the first
// connection. Every step saves ordinary settings and may be skipped; the server
// keeps the place, so the guide goes on where it was left.
export function SetupPage({auth,dark,toggleTheme,onAccount,onClose}:{auth:AuthState;dark:boolean;toggleTheme:()=>void;onAccount:(change:Partial<AuthState>)=>void;onClose:()=>void}){
  const {t}=useI18n()
  const loaded=useResource(load,[])
  const [step,setStep]=useState<Step|null>(null)
  const [password,setPassword]=useState(false) // the password step is part of this visit
  const [backwards,setBackwards]=useState(false)
  const [leaving,setLeaving]=useState(false)
  const [error,setError]=useState('')
  const data=loaded.data
  useEffect(()=>{if(data&&!step){setPassword(data.setup.example_password);setStep(data.setup.example_password?'password':data.setup.step)}},[data,step])
  useEffect(()=>{document.querySelector('.setup-main')?.scrollTo(0,0)},[step])
  if(!data||!step)return <div className="center">{loaded.error&&!data?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>}</div>
  const team=data.system.usage_mode==='team'
  const steps:Step[]=[...(password?['password'] as const:[]),'usage','models',...(team?['signup'] as const:[]),'connect','done']
  const at=Math.max(0,steps.indexOf(step))
  const merge=(change:Partial<Data>)=>loaded.setData(d=>d&&{...d,...change})
  const go=async(to:Step)=>{
    setError('');setBackwards(steps.indexOf(to)<steps.indexOf(step))
    if(to!=='password')await api(SETUP_PATH,{method:'PATCH',...jsonBody({step:to})}).catch(()=>{})
    if(to==='done')await load().then(loaded.setData,()=>{})
    setStep(to)
  }
  const leave=async(state:'later'|'done')=>{
    setLeaving(true);setError('')
    try{await api(SETUP_PATH,{method:'PATCH',...jsonBody({state})});onClose()}
    catch(e){setError(t((e as Error).message));setLeaving(false)}
  }
  const again=data.setup.state==='again'
  // Step 1 may have switched to team use, so the next step follows from the
  // latest settings instead of the list this render was made with.
  const after=(mode=data.system.usage_mode)=>step==='models'?(mode==='team'?'signup':'connect'):steps[Math.min(at+1,steps.length-1)]
  const props:StepProps={data,merge,back:at>(password?1:0)?()=>void go(steps[at-1]):undefined,next:()=>void go(after()),skip:()=>void go(after())}
  return <div className="setup">
    <header className="setup-top">
      <span className="setup-brand"><BrandLogo size={24}/><strong>{t('Setup guide')}</strong></span>
      <div><ToolGroup><LangThemeSwitch dark={dark} toggleTheme={toggleTheme}/></ToolGroup>
        {step!=='password'&&step!=='done'&&<Button auto scale={.75} loading={leaving} onClick={()=>void leave(again?'done':'later')}>{t(again?'Leave the guide':'Set up later')}</Button>}</div>
    </header>
    <ol className="setup-progress" aria-label={t('Progress')}>{steps.map((s,i)=><li key={s} className={i<at?'past':i===at?'now':''} aria-current={i===at?'step':undefined}><i/><span>{t(NAMES[s])}</span></li>)}</ol>
    <main className="setup-main"><div className={`setup-step${backwards?' back':''}`} key={step}>
      {error&&<p className="form-error" role="alert">{error}</p>}
      {step==='password'?<PasswordStep onDone={view=>{setCSRF(view.csrf_token);onAccount({user:view.user,csrf_token:view.csrf_token});merge({setup:{...data.setup,example_password:false}});void go(data.setup.step)}}/>
      :step==='usage'?<UsageStep {...props} me={auth.user.id}/>
      :step==='models'?<ModelStep {...props}/>
      :step==='signup'?<SignupStep {...props}/>
      :step==='connect'?<ConnectStep {...props}/>
      :<DoneStep data={data} busy={leaving} onOpen={to=>void go(to)} onClose={()=>void leave('done')}/>}
    </div></main>
  </div>
}

function Heading({title,text}:{title:string;text:string}){
  return <><h1>{title}</h1><p className="setup-lead">{text}</p></>
}
function Notes({items}:{items:SetupNote[]}){
  const {t}=useI18n()
  return <ul className="setup-notes">{items.map(({key,level})=>{const note=SETUP_NOTES[key];return note&&<li key={key} className={level}>{level==='fix'?<Warning size={17}/>:<Info size={17}/>}<div><strong>{t(note.title)}</strong><small>{t(note.text)}</small></div></li>})}</ul>
}
function Actions({back,skip,children}:{back?:()=>void;skip?:()=>void;children:React.ReactNode}){
  const {t}=useI18n()
  return <div className="setup-actions">{back&&<Button auto onClick={back}>{t('Back')}</Button>}<span/>{skip&&<Button auto type="abort" onClick={skip}>{t('Skip this step')}</Button>}{children}</div>
}
// useSave runs the request behind a primary button and keeps its error.
function useSave(){
  const {t}=useI18n()
  const [busy,setBusy]=useState(false),[error,setError]=useState('')
  const run=async(work:()=>Promise<void>)=>{setBusy(true);setError('');try{await work()}catch(e){setError(t((e as Error).message));setBusy(false)}}
  return {busy,setBusy,error,setError,run}
}

function PasswordStep({onDone}:{onDone:(view:AuthState)=>void}){
  const {t}=useI18n()
  const save=useSave()
  const [value,setValue]=useState(''),[repeat,setRepeat]=useState('')
  const check=useCheck({value:newPassword(t,t('New password'),value),repeat:sameAs(t,repeat,value)})
  const submit=(e:React.FormEvent)=>{
    e.preventDefault()
    if(save.busy||!check.ok())return
    void save.run(async()=>onDone(await api<AuthState>(SETUP_PATH+'/password',{method:'PUT',...jsonBody({password:value})})))
  }
  return <form onSubmit={submit}>
    <Heading title={t('Choose your own password')} text={t('This account still has the password from the example configuration, which is public. Replace it before you go on.')}/>
    <div className="setup-field"><label htmlFor="setup-pass">{t('New password')}</label><input id="setup-pass" className="setting-input plain" type="password" autoComplete="new-password" autoFocus aria-invalid={!!check.of('value')||undefined} value={value} onChange={e=>setValue(e.target.value)}/><FieldError text={check.of('value')}/><small>{t('At least 10 characters.')}</small></div>
    <div className="setup-field"><label htmlFor="setup-pass2">{t('Repeat the password')}</label><input id="setup-pass2" className="setting-input plain" type="password" autoComplete="new-password" aria-invalid={!!check.of('repeat')||undefined} value={repeat} onChange={e=>setRepeat(e.target.value)}/><FieldError text={check.of('repeat')}/></div>
    {save.error&&<p className="form-error" role="alert">{save.error}</p>}
    <Actions><Button auto type="secondary" htmlType="submit" loading={save.busy}>{t('Save and continue')}</Button></Actions>
  </form>
}

const MODES=[
  ['personal',User,'Personal','For your own code, with a simpler console'],
  ['team',Users,'Team or company','Share code indexes with colleagues'],
] as const
function UsageStep({data,merge,back,next,me}:StepProps&{me:string}){
  const {t}=useI18n()
  const {setSite}=useSite()
  const save=useSave()
  const {system,log,setup}=data
  const [mode,setMode]=useState<'personal'|'team'>(system.usage_mode==='team'?'team':'personal')
  const [company,setCompany]=useState(system.company_name)
  const [content,setContent]=useState(log.content)
  const viewers=log.viewers.map(v=>v.id)
  const submit=()=>void save.run(async()=>{
    // Someone has to be able to look at what is recorded.
    if(content!==log.content||content&&!viewers.length)merge({log:await api<ModelLogSettings>(LOG_PATH,{method:'PATCH',...jsonBody({content,viewers:content?(viewers.length?viewers:[me]):viewers})})})
    const change={...(mode!==system.usage_mode&&{usage_mode:mode}),...(mode==='team'&&company.trim()!==system.company_name&&{company_name:company.trim()})}
    if(Object.keys(change).length){const saved=await api<SystemSettings>(SYSTEM_PATH,{method:'PATCH',...jsonBody(change)});merge({system:saved});setSite(saved)}
    next()
  })
  return <>
    <Heading title={t('How will you use BCE?')} text={t('You can change this at any time; your data is not affected.')}/>
    <Notes items={setup.checks.filter(c=>c.level==='fix')}/>
    <div className="setup-choices two" role="radiogroup" aria-label={t('How will you use BCE?')}>{MODES.map(([key,Mark,label,text])=>
      <button key={key} type="button" role="radio" aria-checked={mode===key} onClick={()=>setMode(key)}><Mark size={20}/><span><strong>{t(label)}</strong><small>{t(text)}</small></span>{mode===key&&<Check size={18}/>}</button>)}</div>
    {mode==='team'&&<div className="setup-field"><label htmlFor="setup-company">{t('Company name')} <em>{t('optional')}</em></label><input id="setup-company" className="setting-input plain" maxLength={40} value={company} onChange={e=>setCompany(e.target.value)}/><small>{t('Shown on the homepage and in the console.')}</small></div>}
    <div className="setup-switch"><div><strong>{t('Record what is sent to models')}</strong><small>{t('Kept for 30 days for review. Only you can view it at first.')}</small></div><Toggle label={t('Record what is sent to models')} checked={content} onChange={setContent}/></div>
    {save.error&&<p className="form-error" role="alert">{save.error}</p>}
    <Actions back={back}><Button auto type="secondary" loading={save.busy} onClick={submit}>{t('Continue')}</Button></Actions>
  </>
}

// A service and the settings it stands for. SiliconFlow is the only one with
// embedding, reranking and language models, so its key serves them all.
type Service='siliconflow'|'voyage'|'ollama'|'custom'
const SILICONFLOW='https://api.siliconflow.cn/v1'
const SERVICES:Record<Service,{name:string;text:string;values:Partial<RetrievalSettings>}>={
  siliconflow:{name:'SiliconFlow',text:'One key covers all models',values:{embedding_provider:'openai-compatible',embedding_url:SILICONFLOW,embedding_model:'Qwen/Qwen3-Embedding-8B',embedding_dimensions:0,embedding_input_type:false,reranker_enabled:true,reranker_separate:false,reranker_model:'Qwen/Qwen3-Reranker-8B',enhancer_provider:'openai-compatible',enhancer_url:SILICONFLOW,enhancer_model:'Qwen/Qwen3.5-9B',summary_model:'Qwen/Qwen3-8B'}},
  voyage:{name:'Voyage AI',text:'Models made for code',values:{embedding_provider:'openai-compatible',embedding_url:'https://api.voyageai.com/v1',embedding_model:'voyage-code-4',embedding_dimensions:0,embedding_input_type:true,reranker_enabled:true,reranker_separate:false,reranker_model:'rerank-2.5'}},
  ollama:{name:'Ollama',text:'Runs on your own machine',values:{embedding_provider:'ollama',embedding_url:'http://ollama:11434',embedding_model:'qwen3-embedding:0.6b',embedding_dimensions:1024,embedding_input_type:false,reranker_enabled:false}},
  custom:{name:'Another service',text:'Any OpenAI-compatible address',values:{embedding_provider:'openai-compatible',embedding_input_type:false,embedding_dimensions:0}},
}
const serviceOf=(s:RetrievalSettings):Service=>s.embedding_provider==='ollama'?'ollama':s.embedding_url.includes('api.siliconflow.cn')?'siliconflow':s.embedding_url.includes('api.voyageai.com')?'voyage':'custom'

function ModelStep({data,merge,back,next,skip}:StepProps){
  const {t}=useI18n()
  const {models:stored,setup}=data
  const save=useSave()
  const current=serviceOf(stored)
  const [service,setService]=useState<Service>(current)
  // The service in use keeps its own models and address; another one starts
  // with what it is known for.
  const start=(s:Service):RetrievalSettings=>s===current?stored:{...stored,...(s==='custom'&&{embedding_url:'',embedding_model:'',reranker_model:'',reranker_separate:false}),...SERVICES[s].values}
  const [form,setForm]=useState(()=>start(current))
  const [key,setKey]=useState('')
  const [checks,setChecks]=useState<ModelTestResult['checks']>([])
  const [confirming,setConfirming]=useState(false)
  const pick=(s:Service)=>{if(s!==service){setService(s);setForm(start(s));setKey('');check.clear()}}
  useEffect(()=>{setChecks([]);save.setError('')},[form,key]) // eslint-disable-line react-hooks/exhaustive-deps
  const failed=checks.some(c=>!c.ok)
  const own=service==='ollama'||service==='custom'
  const values={...form,...(service==='custom'&&{reranker_enabled:!!form.reranker_model.trim()})}
  // The language model may have been moved to another service since; that one
  // keeps its keys.
  const language=service==='siliconflow'&&values.enhancer_url.includes('api.siliconflow.cn')
  // Keys are replaced, not added to. A service without keys still gets a word,
  // so that the key of the previous address is never sent to it.
  const entered=key.trim()||(own&&form.embedding_url!==stored.embedding_url?'none':'')
  const keyEditsOf=(from:RetrievalSettings)=>entered?{embedding_api_key:{remove:(from.embedding_api_keys||[]).map(k=>k.id),add:[entered]},...(language&&{enhancer_api_key:{remove:(from.enhancer_api_keys||[]).map(k=>k.id),add:[entered]}})}:{}
  const reembeds=values.embedding_model!==stored.embedding_model||values.embedding_dimensions!==stored.embedding_dimensions
  const check=useCheck({
    embedding_url:own&&needAddress(t,t('Service URL'),form.embedding_url),
    key:!own&&(service!==current||!setup.model_key)&&need(t,t('API key'),key),
    embedding_model:own&&need(t,t('Embedding model'),form.embedding_model),
  })
  const test=()=>check.ok()&&void save.run(async()=>{
    const probe=(target:string)=>api<ModelTestResult>(MODELS_PATH+'/test',{method:'POST',...jsonBody({target,settings:values,key_edits:keyEditsOf(stored)})}).then(v=>v.checks)
    const results=(await Promise.all([probe('semantic'),...(language?[probe('language')]:[])])).flat()
    if(results.some(c=>!c.ok)){setChecks(results);save.setBusy(false);return}
    await store()
  })
  const store=async(confirmed=false)=>{
    if(!confirmed&&reembeds&&setup.state==='again'){save.setBusy(false);setConfirming(true);return}
    setConfirming(false)
    const change=Object.fromEntries((Object.keys(values) as (keyof RetrievalSettings)[]).filter(k=>JSON.stringify(values[k])!==JSON.stringify(stored[k])).map(k=>[k,values[k]]))
    // Only what was changed here is sent, so settings saved elsewhere since this
    // page was opened are no reason to start over.
    const send=(from:RetrievalSettings)=>api<RetrievalSettings>(MODELS_PATH,{method:'PATCH',...jsonBody({...change,version:from.version,key_edits:keyEditsOf(from)})})
    if(Object.keys(change).length||entered){
      const saved=await send(stored).catch(async e=>{if((e as ApiError).status!==409)throw e;return send(await api<RetrievalSettings>(MODELS_PATH))})
      merge({models:saved,setup:{...setup,model_key:true}})
    }
    next()
  }
  const text=(name:'embedding_url'|'embedding_model'|'reranker_model',label:string,placeholder:string,hint?:string,optional?:boolean)=><div className="setup-field"><label htmlFor={name}>{t(label)}{optional&&<> <em>{t('optional')}</em></>}</label>
    <input id={name} className="setting-input" spellCheck={false} aria-invalid={!!check.of(name)||undefined} placeholder={placeholder} value={form[name]} onChange={e=>setForm(f=>({...f,[name]:e.target.value}))}/><FieldError text={check.of(name)}/>{hint&&<small>{t(hint)}</small>}</div>
  const models=[values.embedding_model,values.reranker_enabled&&values.reranker_model,language&&values.enhancer_model].filter(Boolean)
  return <>
    <Heading title={t('Connect the models')} text={t('Semantic search needs an embedding model; without one only keyword search works. Changing it later processes every project again, so choose it before the first project.')}/>
    <div className="setup-choices two" role="radiogroup" aria-label={t('Model service')}>{(Object.keys(SERVICES) as Service[]).map(s=>
      <button key={s} type="button" role="radio" aria-checked={service===s} onClick={()=>pick(s)}><span><strong>{t(SERVICES[s].name)}</strong><small>{t(SERVICES[s].text)}</small></span>{service===s&&<Check size={18}/>}</button>)}</div>
    {own&&text('embedding_url','Service URL',service==='ollama'?'http://ollama:11434':'https://api.example.com/v1',service==='ollama'?'This is the address of the Ollama started by Docker Compose. Enter another one if yours runs elsewhere.':undefined)}
    {service!=='ollama'&&<div className="setup-field"><label htmlFor="setup-key">{t('API key')}{service==='custom'&&<> <em>{t('optional')}</em></>}</label>
      <input id="setup-key" className="setting-input" type="password" autoComplete="off" spellCheck={false} placeholder={service===current&&setup.model_key&&!own?t('Already set; leave blank to keep it'):''} aria-invalid={!!check.of('key')||undefined} value={key} onChange={e=>setKey(e.target.value)}/><FieldError text={check.of('key')}/>
      {service==='custom'&&<small>{t('Leave blank for a service without keys.')}</small>}</div>}
    {own&&text('embedding_model','Embedding model','')}
    {service==='custom'&&text('reranker_model','Reranker model','','Improves the order of the results. Leave blank if the service has none.',true)}
    {!own&&<p className="setup-models">{t('Models in use')}{models.map(m=><code key={m as string}>{m}</code>)}</p>}
    {service!=='siliconflow'&&<p className="setup-hint">{t('Prompt enhancement and code summaries use a language model, which you can set later under Settings › Model services.')}</p>}
    {checks.length>0&&<TestDetails test={{busy:false,error:'',checks,run:test}}/>}
    {save.error&&<p className="form-error" role="alert">{save.error}</p>}
    <Actions back={back} skip={failed?undefined:skip}>
      {failed&&<Button auto type="abort" disabled={save.busy} onClick={()=>check.ok()&&void save.run(()=>store())}>{t('Save anyway')}</Button>}
      <Button auto type="secondary" loading={save.busy} onClick={test}>{t(failed?'Test again':'Test and continue')}</Button></Actions>
    {confirming&&<ConfirmModal title={t('Re-embed every project?')} text={t('The embedding model or its dimensions have changed. Saving re-embeds every project, which takes time and incurs API usage.')}
      confirmLabel={t('Save and re-embed')} onCancel={()=>setConfirming(false)} onConfirm={()=>void save.run(()=>store(true))}/>}
  </>
}

function SignupStep({data,merge,back,next,skip}:StepProps){
  const {t}=useI18n()
  const save=useSave()
  const {system,setup}=data
  const [open,setOpen]=useState(system.registration_enabled&&!setup.close_signup)
  const [domains,setDomains]=useState(system.signup_email_domains)
  const check=useCheck({domains:open&&emailDomains(t,domains)})
  const submit=()=>check.ok()&&void save.run(async()=>{
    const saved=await api<SystemSettings>(SYSTEM_PATH,{method:'PATCH',...jsonBody({registration_enabled:open,...(open&&domains!==system.signup_email_domains&&{signup_email_domains:domains})})})
    merge({system:saved,setup:{...setup,close_signup:false}});next()
  })
  return <>
    <Heading title={t('Who may create an account?')} text={t('Administrators can always create accounts and send team invitations.')}/>
    <div className="setup-choices" role="radiogroup" aria-label={t('Who may create an account?')}>{([[false,'Only administrators','Recommended for a company. Nobody can sign up on their own.'],[true,'Anyone with an allowed email','People sign up with a code sent to their mailbox.']] as const).map(([value,label,text])=>
      <button key={label} type="button" role="radio" aria-checked={open===value} onClick={()=>setOpen(value)}><span><strong>{t(label)}</strong><small>{t(text)}</small></span>{open===value&&<Check size={18}/>}</button>)}</div>
    {open&&<div className="setup-field"><label htmlFor="setup-domains">{t('Allowed email domains')} <em>{t('optional')}</em></label><input id="setup-domains" className="setting-input plain" spellCheck={false} aria-invalid={!!check.of('domains')||undefined} value={domains} onChange={e=>setDomains(e.target.value)}/><FieldError text={check.of('domains')}/><small>{t('Separate several with commas.')}</small></div>}
    {open&&<Notes items={setup.checks.filter(c=>c.key==='smtp')}/>}
    <p className="setup-hint">{t('To let colleagues sign in with their company account, connect it later under Settings › Login & signup.')}</p>
    {save.error&&<p className="form-error" role="alert">{save.error}</p>}
    <Actions back={back} skip={skip}><Button auto type="secondary" loading={save.busy} onClick={submit}>{t('Continue')}</Button></Actions>
  </>
}

const TOOLS=[['claude','Claude Code'],['codex','Codex'],['json','Other tools']] as const
const POLL=3000
function ConnectStep({data,merge,back,next,skip}:StepProps){
  const {t}=useI18n()
  const [tool,setTool]=useState<typeof TOOLS[number][0]>('claude')
  const [copied,copy]=useCopy()
  // The personal token is made on the first visit and can be shown again.
  // One whose text can no longer be read is in use, so only the user replaces it.
  const create=()=>api<{token:string}>('/api/v1/me/ace-token',{method:'POST'}).then(v=>v.token)
  const token=useResource(()=>api<{token:string;exists:boolean}>('/api/v1/me/ace-token').then(v=>v.token||v.exists?v.token:create()),[])
  const [replacing,setReplacing]=useState(false)
  const replace=useSave()
  const connected=data.setup.connected
  const latest=useRef(data);latest.current=data
  useEffect(()=>{
    if(connected)return
    const timer=window.setInterval(()=>{if(!document.hidden)api<AuthState>('/api/v1/me').then(v=>{if(v.client)merge({setup:{...latest.current.setup,connected:true}})}).catch(()=>{})},POLL)
    return()=>window.clearInterval(timer)
  },[connected]) // eslint-disable-line react-hooks/exhaustive-deps
  const args=`npx -y bce-tool --base-url ${siteBaseUrl()} --token `
  const snippet=(secret:string)=>tool==='json'?buildMcpConfig().replace(/("--token",\s*")[^"]*(")/,(_,a,b)=>a+secret+b):`${tool} mcp add bce -- ${args}${secret}`
  return <>
    <Heading title={t('Connect your coding tool')} text={t('The configuration contains your personal token. Keep it out of shared files and repositories.')}/>
    <Segmented large value={tool} options={TOOLS.map(([k,name])=>[k,t(name)] as const)} label={t('Coding tool')} onChange={setTool}/>
    {token.error?<LoadError error={token.error} onRetry={token.reload}/>:<div className="setup-code"><pre><code>{snippet('bce_••••••••')}</code></pre><Button auto scale={.7} disabled={!token.data} onClick={()=>copy(snippet(token.data||''))}><TextSwap text={copied?t('Copied'):t('Copy')}/></Button></div>}
    {token.data===''&&<p className="setup-hint">{t('Your token can no longer be shown. Use the one you have kept, or make a new one.')} <button type="button" className="text-link" onClick={()=>setReplacing(true)}>{t('Regenerate')}</button></p>}
    {replacing&&<ConfirmModal title={t('Regenerate')} text={t('The current token stops working immediately; every MCP / BCE client using it must be updated with the new one.')} confirmLabel={t('Regenerate')} danger busy={replace.busy} error={replace.error}
      onCancel={()=>setReplacing(false)} onConfirm={()=>void replace.run(async()=>{token.setData(await create());setReplacing(false)})}/>}
    <p className="setup-hint">{t(tool==='json'?'Add it to the MCP configuration of your tool, then restart the tool.':'Run it in a terminal, then restart the tool.')}</p>
    <div className={`setup-wait${connected?' ok':''}`} role="status">{connected?<CheckInCircle size={18}/>:<i/>}<div><strong>{t(connected?'Connected':'Waiting for the first search')}</strong><small>{t(connected?'The project is indexed on its first search.':'Ask your agent a question about a project. This page notices it by itself.')}</small></div></div>
    <Actions back={back} skip={connected?undefined:skip}>{connected&&<Button auto type="secondary" onClick={next}>{t('Continue')}</Button>}</Actions>
  </>
}

function DoneStep({data,busy,onOpen,onClose}:{data:Data;busy:boolean;onOpen:(step:SetupStep)=>void;onClose:()=>void}){
  const {t}=useI18n()
  const {setup,system,models}=data
  const team=system.usage_mode==='team'
  const rows:[SetupStep,string,boolean,string][]=[
    ['usage','How BCE is used',true,t(team?'Team or company':'Personal')],
    ['models','Model services',setup.model_key,setup.model_key?models.embedding_model:t('No API key yet, so only keyword search works')],
    ...(team?[['signup','Signup',!setup.close_signup,t(system.registration_enabled?'Anyone with an allowed email':'Only administrators')]] as [SetupStep,string,boolean,string][]:[]),
    ['connect','Coding tool',setup.connected,t(setup.connected?'Connected':'Not connected yet')],
  ]
  return <>
    <Heading title={t(rows.every(r=>r[2])?'BCE is ready':'You can start now')} text={t('Everything can be changed in the settings, where you can also open this guide again.')}/>
    <ul className="setup-summary">{rows.map(([step,label,ok,value])=><li key={step} className={ok?'ok':''}>{ok?<CheckInCircle size={18}/>:<i/>}<div><strong>{t(label)}</strong><small>{value}</small></div><button type="button" className="text-link" onClick={()=>onOpen(step)}>{t(ok?'Change':'Set up')}</button></li>)}</ul>
    {setup.checks.length>0&&<><h2>{t('For the person who runs the server')}</h2><Notes items={setup.checks}/></>}
    <Actions><Button auto type="secondary" loading={busy} onClick={onClose}>{t('Open the console')}</Button></Actions>
  </>
}
