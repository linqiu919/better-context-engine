import { AtSign, Check, Copy, LogIn, Server, Users } from '@geist-ui/icons'
import type { LinuxDoSettings, OAuthSettings } from '../types'
import { useI18n } from '../i18n'
import { Panel } from '../components/Panel'
import { Segmented } from '../components/Segmented'
import { SettingRow, Toggle } from '../components/SettingRow'
import { sameOrigin } from '../components/ApiKeysField'
import { useCopy } from '../hooks/useCopy'
import type { SitePanel } from './settingsGeneral'

// SignupPanel edits which email addresses may register an account; it is saved
// with the rest of the page.
export const SignupPanel:SitePanel=({value,changed,onChange})=>{
  const {t}=useI18n()
  return <Panel title={t('Email signup')} icon={AtSign} sub={t('Applies to new registrations only; existing accounts are not affected.')} flush className="wide">
    <SettingRow label={t('Allowed email domains')} hint={t('Separated by commas, offered in this order on the sign-up page. Leave blank for gmail.com, 163.com and qq.com.')} changed={changed('signup_email_domains')}>
      <input className="setting-input" aria-label={t('Allowed email domains')} spellCheck={false} autoComplete="off" placeholder="gmail.com, 163.com, qq.com" value={value.signup_email_domains} onChange={e=>onChange({signup_email_domains:e.target.value})}/>
    </SettingRow>
  </Panel>
}

function CallbackRow({uri,hint}:{uri:string;hint:string}){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  return <SettingRow label={t('Callback URL')} hint={hint}>
    {uri?<div className="copy-field">
      <input className="setting-input" readOnly aria-label={t('Callback URL')} value={uri} onFocus={e=>e.target.select()}/>
      <button type="button" className="icon-button" aria-label={t(copied?'Copied':'Copy')} title={t(copied?'Copied':'Copy')} onClick={()=>copy(uri)}>{copied?<Check size={15}/>:<Copy size={15}/>}</button>
    </div>:<small className="setting-hint warn">{t('BCE_PUBLIC_URL is not set. Set it and restart the service before enabling this login.')}</small>}
  </SettingRow>
}

export type LinuxDoDraft=LinuxDoSettings&{client_secret:string}

// LinuxDoPanel edits the LinuxDo sign-in. It is separate from the OAuth2 login
// because it links accounts by forum ID and checks the trust level.
export function LinuxDoPanel({value,changed,onChange}:{value:LinuxDoDraft;changed:(field:keyof LinuxDoDraft)=>boolean;onChange:(patch:Partial<LinuxDoDraft>)=>void}){
  const {t}=useI18n()
  return <Panel title={t('LinuxDo login')} icon={Users} sub={t('For LinuxDo forum accounts with trust level 1 or higher.')} flush className="wide paired">
    <SettingRow inline label={t('Enable LinuxDo login')} hint={t('Accounts created with LinuxDo have no password, so their owners cannot sign in while this is off.')} changed={changed('enabled')}>
      <Toggle label={t('Enable LinuxDo login')} checked={value.enabled} disabled={!value.enabled&&!value.redirect_uri} onChange={enabled=>onChange({enabled})}/>
    </SettingRow>
    <CallbackRow uri={value.redirect_uri} hint={t('Register this address at connect.linux.do.')}/>
    <SettingRow label="Client ID" changed={changed('client_id')}>
      <input className="setting-input" aria-label="Client ID" spellCheck={false} autoComplete="off" value={value.client_id} onChange={e=>onChange({client_id:e.target.value})}/>
    </SettingRow>
    <SettingRow label={t('Client Secret')} hint={t('Stored encrypted and never shown again.')} changed={changed('client_secret')}>
      <input className="setting-input" type="password" autoComplete="new-password" aria-label={t('Client Secret')} value={value.client_secret} placeholder={value.client_secret_set?t('Set. Leave blank to keep it.'):''} onChange={e=>onChange({client_secret:e.target.value})}/>
    </SettingRow>
  </Panel>
}

// client_secret is write-only: the server only tells whether one is stored.
export type OAuthDraft=OAuthSettings&{client_secret:string}
type TextKey='name'|'client_id'|'authorize_url'|'token_url'|'userinfo_url'|'scopes'|'id_field'|'username_field'|'email_field'

// OAuthPanels edits the sign-in with the company's own OAuth2 service; it is
// saved with the rest of the page.
export function OAuthPanels({value,stored,changed,onChange}:{value:OAuthDraft;stored:OAuthSettings;changed:(field:keyof OAuthDraft)=>boolean;onChange:(patch:Partial<OAuthDraft>)=>void}){
  const {t}=useI18n()
  const text=(key:TextKey,label:string,placeholder:string,hint?:string,plain?:boolean)=><SettingRow label={t(label)} hint={hint&&t(hint)} changed={changed(key)}>
    <input className={`setting-input${plain?' plain':''}`} aria-label={t(label)} spellCheck={false} autoComplete="off" maxLength={key==='name'?40:undefined} placeholder={placeholder} value={value[key]} onChange={e=>onChange({[key]:e.target.value})}/>
  </SettingRow>
  const toggle=(key:'enabled'|'auto_create',label:string,hint:string,disabled=false)=><SettingRow inline label={t(label)} hint={t(hint)} changed={changed(key)}>
    <Toggle label={t(label)} checked={value[key]} disabled={disabled} onChange={next=>onChange({[key]:next})}/>
  </SettingRow>
  const moved=stored.client_secret_set&&!!stored.token_url&&!sameOrigin(stored.token_url,value.token_url)
  return <>
    <Panel title={t('OAuth2 login')} icon={LogIn} sub={t('Connects the company’s own authorization service; username and password login stays available.')} flush>
      {toggle('enabled','Enable OAuth2 login','Shows a sign-in button on the login page.',!value.enabled&&!value.redirect_uri)}
      {text('name','Login name',t('e.g. Company SSO'),'Shown on the sign-in button.',true)}
      <CallbackRow uri={value.redirect_uri} hint={t('Register this address with the authorization service.')}/>
      {text('client_id','Client ID','')}
      <SettingRow label={t('Client Secret')} hint={t('Stored encrypted and never shown again.')} changed={changed('client_secret')}>
        <input className="setting-input" type="password" autoComplete="new-password" aria-label={t('Client Secret')} value={value.client_secret} placeholder={stored.client_secret_set&&!moved?t('Set. Leave blank to keep it.'):''} onChange={e=>onChange({client_secret:e.target.value})}/>
        {moved&&!value.client_secret&&<small className="setting-hint warn">{t('The token address points to another server, so the secret must be entered again.')}</small>}
      </SettingRow>
      <SettingRow label={t('Client authentication')} hint={t('How the token request carries the client credentials.')} changed={changed('auth_style')}>
        <Segmented large value={value.auth_style} label={t('Client authentication')} onChange={v=>onChange({auth_style:v})} options={[['basic','HTTP Basic'],['post',t('Request body')]] as const}/>
      </SettingRow>
      {toggle('auto_create','Create accounts automatically','Opens an account at the first login. When off, only existing accounts with the same verified email can log in.')}
    </Panel>
    <Panel title={t('Service addresses and fields')} icon={Server} sub={t('Authorization code flow with PKCE; works with OpenID Connect services.')} flush>
      {text('authorize_url','Authorization URL','https://sso.example.com/oauth2/authorize')}
      {text('token_url','Token URL','https://sso.example.com/oauth2/token')}
      {text('userinfo_url','User info URL','https://sso.example.com/oauth2/userinfo')}
      {text('scopes','Scope','openid profile email','Separated by spaces.')}
      {text('id_field','User ID field','sub','A unique value that never changes. Use dots for nested fields, e.g. data.id.')}
      {text('username_field','Username field','preferred_username','Used to name new accounts.')}
      {text('email_field','Email field','email','Used only when the service returns email_verified as true.')}
    </Panel>
  </>
}
