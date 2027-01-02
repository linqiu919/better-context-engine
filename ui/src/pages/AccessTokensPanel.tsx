import { useState } from 'react'
import { MultiSelect, Select } from '../components/Select'
import { Button } from '../components/Button'
import { Check, Copy, Eye, Key, Plus, RefreshCw, Slash } from '../icons'
import { api, jsonBody } from '../api'
import type { ApiScope, ApiToken, ManagedProject, PersonalToken, Team } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { FieldError, TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need } from '../lib/checks'
import { PageHeader } from '../components/PageHeader'
import { RowActions } from '../components/RowMenu'
import { ConfirmModal } from '../components/ConfirmModal'
import { DetailModal } from '../components/DetailModal'
import { Empty } from '../components/Empty'
import { LoadError } from '../components/LoadError'
import { teamApi } from '../components/TeamModals'
import { useCopy } from '../hooks/useCopy'
import type { Resource } from '../hooks/useResource'
import { TextSwap } from '../components/TextSwap'
import { formatFull, formatRecent, maskToken, projectLabel } from '../lib/format'
import { siteBaseUrl } from '../site/mcpConfig'
import { useEscape } from '../hooks/useEscape'

const scopeLabel:Record<ApiScope,string>={search:'Search',ingest:'Push',config_read:'View & test configuration',config_write:'Change configuration'}
const LIFETIMES=[0,30,90,365]
// The server refuses longer lifetimes for tokens that may change the configuration.
const CONFIG_WRITE_DAYS=30
type Purpose={id:string;label:string;scopes:ApiScope[];days:number;example:string;admin?:boolean}
const PURPOSES:Purpose[]=[
  {id:'search',label:'Search cloud projects',scopes:['search'],days:90,example:'e.g. Review agent'},
  {id:'push',label:'Push code from CI',scopes:['ingest'],days:90,example:'e.g. GitHub Actions'},
  {id:'config',label:'Let an agent manage the configuration',scopes:['search','config_read','config_write'],days:CONFIG_WRITE_DAYS,example:'e.g. Claude Code',admin:true},
]

// AccessTokensPanel lists every token of the account. The first row is the
// personal "bce_" token of MCP clients, which can be copied again at any time.
// The others are restricted "bcek_" tokens: shown once, limited to the chosen
// scopes, optionally to some cloud projects, and revocable one by one. With
// team the list is the team's, which has restricted tokens only.
export function AccessTokensPanel({admin=false,team,personal,tokens,projects}:{admin?:boolean;team?:Team;personal?:Resource<PersonalToken>;tokens:Resource<ApiToken[]>;projects:Resource<ManagedProject[]>}){
  const {t,language}=useI18n()
  const [creating,setCreating]=useState(false)
  const [created,setCreated]=useState<{token:string;scopes:ApiScope[]}|null>(null)
  const [viewing,setViewing]=useState<ApiToken|null>(null)
  const [pendingRevoke,setPendingRevoke]=useState<ApiToken|null>(null)
  const [busy,setBusy]=useState(false)
  const path=team?teamApi(team.id,'/api-tokens'):'/api/v1/me/api-tokens'
  // A deleted project stays in the whitelist on purpose: dropping it could
  // empty the list, and an empty list grants every managed project.
  const projectName=(id:string)=>{const p=projects.data?.find(p=>p.id===id);return p?projectLabel(p.name,p.branch):projects.data?t('Deleted project'):id}
  const revoke=async()=>{
    if(!pendingRevoke||busy)return
    setBusy(true)
    try{await api(`${path}/${encodeURIComponent(pendingRevoke.id)}`,{method:'DELETE'});setPendingRevoke(null);tokens.reload();toast.ok('Token revoked')}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  const expired=(tok:ApiToken)=>!!tok.expires_at&&Date.parse(tok.expires_at)<=Date.now()
  const list=tokens.data
  return <>
    <PageHeader title={t('Access tokens')} actions={<Button auto scale={.7} type="secondary" icon={<Plus/>} onClick={()=>setCreating(true)}>{t('New token')}</Button>}/>
    <p className="settings-intro">{t(team?'For CI and agents that access the team’s cloud projects. They keep working when the person who created them leaves the team.':admin?'MCP clients use the personal token. For CI, agents and managing the configuration, create restricted tokens that can be revoked one by one.':'MCP clients use the personal token. For CI and agents that access cloud projects, create restricted tokens that can be revoked one by one.')}</p>
    {tokens.error&&<LoadError error={tokens.error} onRetry={tokens.reload}/>}
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Access tokens')}>
      <table className="data-table fixed-table card-table token-table">
        <thead><tr><th>{t('Name')}</th><th>{t('Token')}</th><th>{t('Scopes')}</th><th className="wide-only">{t('Projects')}</th><th>{t('Expires')}</th><th className="wide-only">{t('Last used')}</th><th/></tr></thead>
        <tbody>{personal&&<PersonalTokenRow token={personal}/>}{(list||[]).map(tok=><tr key={tok.id}>
          <td className="c-main"><strong className="cut" title={tok.name}>{tok.name}</strong><small className="token-created cut">{tok.creator&&`${tok.creator} · `}{t('Created')} {formatRecent(tok.created_at,language)}</small></td>
          <td><code className="inline-code">{tok.token_prefix}…</code></td>
          <td className="c-meta"><Scopes scopes={tok.scopes}/></td>
          <td className="wide-only">{tok.project_ids.length?<div className="cell-line"><span title={projectName(tok.project_ids[0])}>{projectName(tok.project_ids[0])}</span>{tok.project_ids.length>1&&<small>{t('{n} in total',{n:tok.project_ids.length})}</small>}</div>:t('All cloud projects')}</td>
          <td className="c-side">{!tok.expires_at?t('Never'):expired(tok)?<span className="status-pill warn"><i className="status-dot warn"/><em>{t('Expired')}</em></span>:formatRecent(tok.expires_at,language)}</td>
          <td className="wide-only">{tok.last_used_at?formatRecent(tok.last_used_at,language):'—'}</td>
          <td className="c-act"><RowActions items={[
            {label:t('View'),icon:<Eye/>,onAction:()=>setViewing(tok)},
            {label:t('Revoke'),icon:<Slash/>,danger:true,onAction:()=>{setPendingRevoke(tok)}},
          ]}/></td>
        </tr>)}</tbody>
      </table>
      {team&&list?.length===0&&<Empty icon={Key} title={t('No team tokens yet.')} text={t('Create one for the CI or agent that works for the team.')}/>}
    </div>
    {creating&&<CreateTokenModal path={path} team={team} admin={admin} projects={projects.data||[]} projectsError={projects.error} onRetryProjects={projects.reload} onClose={()=>setCreating(false)} onCreated={v=>{setCreating(false);setCreated(v);tokens.reload()}}/>}
    {created&&<TokenRevealModal token={created.token} scopes={created.scopes} onClose={()=>setCreated(null)}/>}
    {viewing&&<DetailModal title={t('Token details')} onClose={()=>setViewing(null)} rows={[
      [t('Name'),viewing.name],
      [t('Token'),<code>{viewing.token_prefix}…</code>],
      [t('Scopes'),viewing.scopes.map(s=>t(scopeLabel[s])).join(language==='zh'?'、':', ')],
      [t('Projects'),viewing.project_ids.length?<ul>{viewing.project_ids.map(id=><li key={id}>{projectName(id)}</li>)}</ul>:t('All cloud projects')],
      [t('Created'),formatFull(viewing.created_at,language)],
      ...viewing.creator?[[t('Created by'),viewing.creator] as [string,React.ReactNode]]:[],
      [t('Expires'),viewing.expires_at?`${formatFull(viewing.expires_at,language)}${expired(viewing)?` · ${t('Expired')}`:''}`:t('Never')],
      [t('Last used'),viewing.last_used_at?formatFull(viewing.last_used_at,language):'—'],
    ]}/>}
    {pendingRevoke&&<ConfirmModal
      title={t('Revoke access token')} target={pendingRevoke.name}
      text={t('Every CI job, CLI script or agent using this token is rejected immediately. This cannot be undone.')}
      confirmLabel={t('Revoke')} danger busy={busy}
      onCancel={()=>{if(!busy){setPendingRevoke(null)}}} onConfirm={()=>void revoke()}/>}
  </>
}

// Scopes shows the first permissions; the token's details list them all.
const SCOPE_ORDER=Object.keys(scopeLabel) as ApiScope[]
function Scopes({scopes}:{scopes:ApiScope[]}){
  const {t}=useI18n()
  const shown=scopes.length>2?1:2
  return <div className="cell-line">{[...scopes].sort((a,b)=>SCOPE_ORDER.indexOf(a)-SCOPE_ORDER.indexOf(b)).slice(0,shown).map(s=><span key={s} className={`scope-pill ${s}`}>{t(scopeLabel[s])}</span>)}{scopes.length>shown&&<small>{t('{n} in total',{n:scopes.length})}</small>}</div>
}

// PersonalTokenRow is the one token whose plaintext stays readable, unless the
// server's encryption key was replaced: it still works then. A fetch that failed
// leaves it unknown. An
// unknown token must not offer "Generate": generating revokes whatever token
// the user's clients are already using.
function PersonalTokenRow({token}:{token:Resource<PersonalToken>}){
  const {t}=useI18n()
  const plain=token.data?.token||'',exists=!!token.data?.exists
  const [busy,setBusy]=useState(false)
  const [confirming,setConfirming]=useState(false)
  const [copied,copy]=useCopy()
  const generate=async()=>{
    if(busy)return
    setBusy(true)
    try{const v=await api<{token:string}>('/api/v1/me/ace-token',{method:'POST'});token.setData({token:v.token,exists:true});setConfirming(false);toast.ok('Token generated')}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  return <tr>
    <td className="c-main"><strong>{t('Personal token')}</strong><small className="token-created">{t('For MCP clients')}</small></td>
    <td className="c-meta">
      {token.data===null?<LoadError error={token.error} onRetry={token.reload}/>
      :plain?<div className="token-row">
        <code className="inline-code" title={maskToken(plain)}>{plain.slice(0,8)}…{plain.slice(-4)}</code>
        <button type="button" className="icon-button" onClick={()=>copy(plain)} aria-label={t('Copy token')} title={t(copied?'Copied':'Copy token')}>{copied?<Check size={14}/>:<Copy size={14}/>}</button>
      </div>
      :t(exists?'In use, but it can no longer be shown.':'No token generated yet.')}
    </td>
    <td className="c-extra"><Scopes scopes={['search','ingest']}/></td>
    <td className="wide-only">{t('All projects')}</td>
    <td className="c-side">{t('Never')}</td>
    <td className="wide-only">—</td>
    <td className="c-act">
      {token.data!==null&&<RowActions items={[{label:t(exists?'Regenerate':'Generate'),icon:<RefreshCw/>,loading:busy&&!confirming,disabled:busy,onAction:()=>exists?setConfirming(true):void generate()}]}/>}
      {confirming&&<ConfirmModal
        title={t('Regenerate personal token')}
        text={t('The current token stops working immediately; every MCP / BCE client using it must be updated with the new one.')}
        confirmLabel={t('Regenerate')} danger busy={busy}
        onCancel={()=>{setConfirming(false)}} onConfirm={()=>void generate()}/>}
    </td>
  </tr>
}

function CreateTokenModal({path,team,admin,projects,projectsError,onRetryProjects,onClose,onCreated}:{path:string;team?:Team;admin:boolean;projects:ManagedProject[];projectsError:string;onRetryProjects:()=>void;onClose:()=>void;onCreated:(created:{token:string;scopes:ApiScope[]})=>void}){
  const {t}=useI18n()
  const [name,setName]=useState('')
  const [purpose,setPurpose]=useState(PURPOSES[0])
  const [scopes,setScopes]=useState<ApiScope[]>(PURPOSES[0].scopes)
  const [projectIDs,setProjectIDs]=useState<string[]>([])
  const [days,setDays]=useState(PURPOSES[0].days)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const choose=(p:Purpose)=>{setPurpose(p);setScopes(p.scopes);setDays(p.days)}
  // Changing the configuration needs reading it, so the two move together.
  const toggle=(s:ApiScope)=>{
    const on=!scopes.includes(s)
    let next=on?[...scopes,s]:scopes.filter(v=>v!==s)
    if(on&&s==='config_write'){
      if(!next.includes('config_read'))next=[...next,'config_read']
      setDays(CONFIG_WRITE_DAYS)
    }
    if(!on&&s==='config_read')next=next.filter(v=>v!=='config_write')
    setScopes(next)
  }
  const scopeChoices:ApiScope[]=admin?['search','ingest','config_read','config_write']:['search','ingest']
  const canWriteConfig=scopes.includes('config_write')
  const check=useCheck({name:need(t,t('Name'),name),scopes:!scopes.length&&t('Select at least one.')})
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{
      const v=await api<{token:string}>(path,{method:'POST',...jsonBody({name:name.trim(),scopes,project_ids:projectIDs,expires_days:days})})
      onCreated({token:v.token,scopes})
    }catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('New access token')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('New access token')}</h3>
    <p className="modal-text">{team?t('It reaches the cloud projects of {team}, and nothing else.',{team:team.name}):t('This creates a restricted token. Each account has one personal token, for MCP clients: copy or regenerate it in the first row of the list.')}</p>
    <div className="modal-form">
      <div className="modal-field">
        <span>{t('Purpose')}</span>
        <div className="scope-choice" role="radiogroup" aria-label={t('Purpose')}>
          {PURPOSES.filter(p=>admin||!p.admin).map(p=><button key={p.id} type="button" role="radio" aria-checked={purpose.id===p.id} className={purpose.id===p.id?'active':''} onClick={()=>choose(p)}>{t(p.label)}</button>)}
        </div>
      </div>
      <TextField autoFocus label={t('Name')} placeholder={t(purpose.example)} value={name} onChange={setName} error={check.of('name')}/>
      <div className="modal-field">
        <span>{t('Scopes')}</span>
        <div className="scope-choice" role="group" aria-label={t('Scopes')} aria-invalid={!!check.of('scopes')||undefined}>
          {scopeChoices.map(s=><button key={s} type="button" aria-pressed={scopes.includes(s)} className={scopes.includes(s)?'active':''} onClick={()=>toggle(s)}>{t(scopeLabel[s])}</button>)}
        </div>
        <FieldError text={check.of('scopes')}/>
        <p className="modal-hint">{t('Search: retrieval and prompt enhancement. Push: upload and publish via CI or CLI.')}</p>
        {admin&&<p className="modal-hint">{t('Configuration: an agent connects over MCP to view, test, tune and change the retrieval configuration. It never sees API keys, and service addresses and the embedding model still need your confirmation.')}</p>}
      </div>
      <div className="modal-field">
        <span>{t('Projects')}</span>
        <MultiSelect field label={t('Projects')} placeholder={t('All cloud projects')} disabled={!projects.length} value={projectIDs} options={projects.map(p=>[p.id,projectLabel(p.name,p.branch)])} onChange={setProjectIDs}/>
        {projectsError&&<LoadError error={projectsError} onRetry={onRetryProjects}/>}
        <p className="modal-hint">{t(team?'Leave empty to cover every cloud project of the team, including future ones.':'Leave empty to cover every cloud project you own, including future ones.')}</p>
      </div>
      <div className="modal-field">
        <span>{t('Expires')}</span>
        <Select field label={t('Expires')} value={String(days)} options={(canWriteConfig?[CONFIG_WRITE_DAYS]:LIFETIMES).map(d=>[String(d),d?t('{n} days',{n:d}):t('Never')])} onChange={v=>setDays(Number(v))}/>
      </div>
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Create')}</Button></div>
  </form></div>
}

// TokenRevealModal shows a new token's plaintext once; only its hash is kept.
// A configuration token also gets the MCP client entry that uses it.
function TokenRevealModal({token,scopes,onClose}:{token:string;scopes:ApiScope[];onClose:()=>void}){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  const [copiedConfig,copyConfig]=useCopy()
  const snippet=scopes.includes('config_read')?JSON.stringify({mcpServers:{'bce-config':{type:'http',url:`${siteBaseUrl()}/mcp`,headers:{Authorization:`Bearer ${token}`}}}},null,2):''
  return <div className="modal-backdrop"><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Copy your access token')}>
    <h3>{t('Copy your access token')}</h3>
    <p className="modal-text">{t('This is the only time the token is shown. Store it in your CI secrets, CLI environment, or agent configuration now.')}</p>
    <div className="token-row token-reveal">
      <code className="inline-code">{token}</code>
      <button type="button" className="icon-button" onClick={()=>copy(token)} aria-label={t('Copy token')} title={t(copied?'Copied':'Copy token')}>{copied?<Check size={14}/>:<Copy size={14}/>}</button>
      {copied&&<small className="token-copied">{t('Copied')}</small>}
    </div>
    {snippet&&<>
      <p className="modal-text">{t('Add this MCP server to your agent, then ask it to check the retrieval configuration.')}</p>
      <div className="mcp-panel guide-panel">
        <div className="win-chrome"><i/><i/><i/><span>MCP</span><Button auto scale={0.55} type="secondary" className="brand-btn" onClick={()=>copyConfig(snippet)}><TextSwap text={copiedConfig?t('Copied'):t('Copy')}/></Button></div>
        <pre><code>{snippet}</code></pre>
      </div>
    </>}
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Done')}</Button></div>
  </div></div>
}
