import { useRef, useState } from 'react'
import { Button } from '../components/Button'
import { Image as ImageIcon } from '../icons'
import { api, jsonBody } from '../api'
import type { SiteView, SystemSettings } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { address, type SettingProblem } from '../lib/checks'
import { BrandLogo } from '../BrandLogo'
import { CompanyLockup } from '../components/Site'
import { Panel } from '../components/Panel'
import { Segmented } from '../components/Segmented'
import { SettingRow, Toggle } from '../components/SettingRow'
import { companyIcon, ICON_TYPES } from '../lib/icon'
import { SETUP_PATH } from '../lib/setup'

export type SiteDraft=Omit<SiteView,'nav_mcp'|'nav_skill'>&Pick<SystemSettings,'signup_email_domains'>
export type SitePanel=(props:{value:SiteDraft;changed:(field:keyof SiteDraft)=>boolean;wrong:(key:string)=>string|undefined;onChange:(patch:Partial<SiteDraft>)=>void})=>JSX.Element

// CompanyPanel edits the operator's name and icon; they are saved with the
// rest of the page.
export const CompanyPanel:SitePanel=({value,changed,onChange})=>{
  const {t}=useI18n()
  const file=useRef<HTMLInputElement>(null)
  const pick=async(e:React.ChangeEvent<HTMLInputElement>)=>{
    const chosen=e.target.files?.[0];e.target.value=''
    if(!chosen)return
    try{onChange({company_icon:await companyIcon(chosen)})}catch(err){toast.error(err)}
  }
  const {company_name:name,company_icon:icon}=value
  return <Panel title={t('Company information')} sub={t('Shown next to the BCE mark on the homepage and at the top of the console menu.')} flush>
    <SettingRow optional label={t('Company name')} hint={t('Up to 40 characters. Leave blank to hide it.')} changed={changed('company_name')}>
      <input className="setting-input plain" aria-label={t('Company name')} value={name} maxLength={40} onChange={e=>onChange({company_name:e.target.value})}/>
    </SettingRow>
    <SettingRow optional label={t('Company icon')} hint={t('PNG, JPG, SVG or WebP up to 5 MB, preferably square. Scaled to 128 × 128 on upload.')} changed={changed('company_icon')}>
      <div className="icon-field">
        <span className="icon-tile">{icon?<img src={icon} alt={t('Company icon')}/>:<ImageIcon size={18}/>}</span>
        <Button auto scale={.7} onClick={()=>file.current?.click()}>{t(icon?'Replace image':'Upload image')}</Button>
        {icon&&<Button auto scale={.7} onClick={()=>{onChange({company_icon:''})}}>{t('Remove')}</Button>}
        <input ref={file} type="file" accept={ICON_TYPES} hidden onChange={pick}/>
      </div>
    </SettingRow>
    <SettingRow label={t('Preview')} hint={t('Takes effect for all users after saving.')}>
      <div className="brand-previews">{(['light','dark'] as const).map(tone=><div key={tone}>
        <small>{t(tone==='light'?'Light':'Dark')}</small>
        <div className={`brand-preview ${tone}`}><span><BrandLogo size={22}/><strong>BCE</strong></span>
          {name.trim()||icon?<CompanyLockup name={name.trim()} icon={icon}/>:<em>{t('Not set; only BCE is shown')}</em>}</div>
      </div>)}</div>
    </SettingRow>
  </Panel>
}

const LINKS=[
  ['docs_url','Documentation URL','Shown in the account menu and on the homepage.'],
  ['ecosystem_url','Ecosystem plugins URL','Shown in the account menu and on the homepage.'],
  ['github_url','GitHub URL','GitHub icon in the homepage footer.'],
] as const
export const linkProblems=(t:(key:string,values?:Record<string,string|number>)=>string,value:SiteDraft)=>LINKS.map(([key,label]):SettingProblem=>[key,true,address(t,t(label),value[key])])

// LinksPanel edits where the top bar and the footer link to; saved with the
// rest of the page.
export const LinksPanel:SitePanel=({value,changed,wrong,onChange})=>{
  const {t}=useI18n()
  return <Panel title={t('Links')} sub={t('A link left blank is not shown.')} flush>
    {LINKS.map(([key,label,hint])=><SettingRow key={key} optional label={t(label)} hint={t(hint)} error={wrong(key)} changed={changed(key)}>
      <input className="setting-input" type="url" aria-label={t(label)} aria-invalid={!!wrong(key)||undefined} spellCheck={false} maxLength={2048} placeholder="https://" value={value[key]} onChange={e=>onChange({[key]:e.target.value})}/>
    </SettingRow>)}
  </Panel>
}

type Immediate={settings:SystemSettings;onChange:(settings:SystemSettings)=>void}
// UsageModePanel changes the choice made on the first visit; it is saved at
// once. Teams exist only in team use.
export function UsageModePanel({settings,onChange,onSaved}:Immediate&{onSaved:()=>void}){
  const {t}=useI18n()
  const busy=useRef(false)
  const save=async(change:Partial<Pick<SystemSettings,'usage_mode'|'team_create_open'|'org_rules_open'>>)=>{
    if(busy.current)return
    busy.current=true
    // Only a switch moves ahead of the answer: a refused change of use would make
    // whole rows come and go.
    if(!change.usage_mode)onChange({...settings,...change})
    try{onChange(await api<SystemSettings>('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody(change)}));onSaved()}
    catch(e){toast.error(e);onChange(settings)}
    finally{busy.current=false}
  }
  const reopen=async()=>{
    try{await api(SETUP_PATH,{method:'PATCH',...jsonBody({state:'again',step:'usage'})});location.hash='overview';location.reload()}
    catch(e){toast.error(e)}
  }
  return <Panel title={t('How BCE is used')} flush>
    <SettingRow inline label={t('Who uses this site')} hint={t('You can change this at any time; your data is not affected.')}>
      <Segmented large value={settings.usage_mode} label={t('How BCE is used')} onChange={mode=>{if(mode!==settings.usage_mode)void save({usage_mode:mode})}} options={[['personal',t('Personal')],['team',t('Team or company')]] as const}/>
    </SettingRow>
    {settings.usage_mode==='team'&&<><SettingRow inline label={t('Let everyone create teams')} hint={t('Otherwise only administrators can. Team members share cloud projects and repositories.')}>
      <Toggle label={t('Let everyone create teams')} checked={settings.team_create_open} onChange={on=>void save({team_create_open:on})}/>
    </SettingRow>
    <SettingRow inline label={t('Company rules apply to every account')} hint={t('Otherwise only to the members of teams. Keep this off when the accounts belong to people outside the company.')}>
      <Toggle label={t('Company rules apply to every account')} checked={settings.org_rules_open} onChange={on=>void save({org_rules_open:on})}/>
    </SettingRow></>}
    <SettingRow inline label={t('Setup guide')} hint={t('Goes through the main settings step by step. Nothing changes until you save a step.')}>
      <Button auto scale={.7} onClick={()=>void reopen()}>{t('Open')}</Button>
    </SettingRow>
  </Panel>
}

// SwitchesPanel holds the system-level switches, each persisted the moment it
// is toggled: registration (gates email signup and first-time LinuxDo account
// creation) on the login page; cloud projects (gates creating them), the pages
// in the account menu and the check for new versions on the general one.
type SwitchKey='registration_enabled'|'ci_projects_enabled'|'nav_mcp'|'nav_skill'|'update_check_enabled'
export function SwitchesPanel({group,settings,onChange}:Immediate&{group:'general'|'signup'}){
  const {t}=useI18n()
  const [busy,setBusy]=useState(false)
  const toggle=async(key:SwitchKey,next:boolean)=>{
    if(busy)return
    // Optimistic, but one PATCH at a time (the switch is disabled while it
    // runs) so a rollback can never undo a later toggle.
    onChange({...settings,[key]:next});setBusy(true)
    try{onChange(await api<SystemSettings>('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody({[key]:next})}))}
    catch(e){toast.error(e);onChange(settings)}
    finally{setBusy(false)}
  }
  const row=(key:SwitchKey,label:string,hint:string,badge?:string,warning?:string)=><SettingRow inline label={<>{label}{badge&&<span className="exp-badge">{badge}</span>}</>} hint={<>{hint}
    {warning&&<em className="warn">{warning}</em>}</>}>
    <Toggle label={label} checked={settings[key]} disabled={busy} onChange={next=>void toggle(key,next)}/>
  </SettingRow>
  if(group==='signup')return <Panel title={t('Self-service signup')} sub={t('Changes take effect immediately, without saving.')} flush>
    {row('registration_enabled',t('Allow self-service signup'),t('Controls email signup and first-time LinuxDo account creation. Existing accounts are not affected.'),undefined,
      settings.registration_enabled&&!settings.smtp_configured?t('SMTP is not configured — the email signup entry stays hidden until it is.'):undefined)}
  </Panel>
  return <Panel title={t('Feature switches')} sub={t('Changes take effect immediately, without saving.')} flush><div className="switch-grid">
    {row('update_check_enabled',t('Check for new versions'),t('Reads the public release page once a day; nothing about this server is sent. Administrators see new versions in the account menu.'))}
    {row('ci_projects_enabled',t('Allow creating cloud projects'),t('Turning it off only blocks creating new projects; existing ones keep syncing and serving retrieval.'),t('Experimental'))}
    {row('nav_mcp',t('Show MCP setup in the account menu'),t('Turning it off only hides the entry; the page stays reachable.'))}
    {row('nav_skill',t('Show Skill setup in the account menu'),t('Turning it off only hides the entry; the page stays reachable.'))}
  </div></Panel>
}
