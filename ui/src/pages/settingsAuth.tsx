import { Check, Copy } from '../icons'
import type { OAuthSettings, Team } from '../types'
import { useI18n } from '../i18n'
import { address, emailDomains, need, needSecret, type SettingProblem } from '../lib/checks'
import { Panel } from '../components/Panel'
import { Segmented } from '../components/Segmented'
import { SettingRow, Toggle } from '../components/SettingRow'
import { sameOrigin } from '../components/ApiKeysField'
import { useCopy } from '../hooks/useCopy'
import { useReveal } from '../hooks/useReveal'
import type { SiteDraft, SitePanel } from './settingsGeneral'
import { Select } from '../components/Select'

type T=(key:string,values?:Record<string,string|number>)=>string
export const signupProblems=(t:T,value:SiteDraft,shown:boolean):SettingProblem[]=>[['signup_email_domains',shown,emailDomains(t,value.signup_email_domains)]]

// SignupPanel edits which email addresses may register an account; it is saved
// with the rest of the page.
export const SignupPanel:SitePanel=({value,changed,wrong,onChange})=>{
  const {t}=useI18n()
  return <Panel title={t('Email signup')} sub={t('Applies to new registrations only; existing accounts are not affected.')} flush>
    <SettingRow optional error={wrong('signup_email_domains')} label={t('Allowed email domains')} hint={t('Separated by commas, offered in this order on the sign-up page. Leave blank for gmail.com, 163.com and qq.com.')} changed={changed('signup_email_domains')}>
      <input className="setting-input" aria-label={t('Allowed email domains')} aria-invalid={!!wrong('signup_email_domains')||undefined} spellCheck={false} autoComplete="off" placeholder="gmail.com, 163.com, qq.com" value={value.signup_email_domains} onChange={e=>onChange({signup_email_domains:e.target.value})}/>
    </SettingRow>
  </Panel>
}

// client_secret is write-only: the server only tells whether one is stored.
export type OAuthDraft=OAuthSettings&{client_secret:string}
type TextKey='name'|'client_id'|'authorize_url'|'token_url'|'userinfo_url'|'scopes'|'id_field'|'username_field'|'email_field'

// A stored secret is for the server it was entered for.
const needsSecret=(value:OAuthDraft,stored:OAuthSettings)=>!stored.client_secret_set||!!stored.token_url&&!sameOrigin(stored.token_url,value.token_url)
// oauthProblems says what is wrong with the login service. While it is off, its
// fields may be empty.
export function oauthProblems(t:T,value:OAuthDraft,stored:OAuthSettings):SettingProblem[]{
  const on=value.enabled
  const text=(key:'name'|'client_id'|'id_field',label:string):SettingProblem=>[`oauth_${key}`,on,on&&need(t,t(label),value[key])]
  const url=(key:'authorize_url'|'token_url'|'userinfo_url',label:string):SettingProblem=>[`oauth_${key}`,on,on&&need(t,t(label),value[key])||address(t,t(label),value[key])]
  return [
    text('name','Login name'),text('client_id','Client ID'),
    ['oauth_client_secret',on,on&&needsSecret(value,stored)&&needSecret(t,t('Client Secret'),value.client_secret.trim())],
    url('authorize_url','Authorization URL'),url('token_url','Token URL'),url('userinfo_url','User info URL'),text('id_field','User ID field'),
  ]
}

// OAuthPanels edits the sign-in with LinuxDo or the company's own service; it is
// saved with the rest of the page. What it needs shows once it is turned on.
export function OAuthPanels({value,stored,teams,changed,wrong,onChange}:{wrong:(key:string)=>string|undefined;value:OAuthDraft;stored:OAuthSettings;teams:Team[];changed:(field:keyof OAuthDraft)=>boolean;onChange:(patch:Partial<OAuthDraft>)=>void}){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  const reveal=useReveal(value.enabled)
  const text=(key:TextKey,label:string,placeholder:string,hint?:string,plain?:boolean)=><SettingRow label={t(label)} hint={hint&&t(hint)} optional={key==='scopes'||key==='username_field'||key==='email_field'} error={wrong(`oauth_${key}`)} changed={changed(key)}>
    <input className={`setting-input${plain?' plain':''}`} aria-label={t(label)} aria-invalid={!!wrong(`oauth_${key}`)||undefined} spellCheck={false} autoComplete="off" maxLength={key==='name'?40:undefined} placeholder={placeholder} value={value[key]} onChange={e=>onChange({[key]:e.target.value})}/>
  </SettingRow>
  const toggle=(key:'auto_create'|'trust_email'|'only',label:string,hint:string,warning='')=><SettingRow inline label={t(label)} hint={<>{t(hint)}{warning&&<em className="warn">{warning}</em>}</>} changed={changed(key)}>
    <Toggle label={t(label)} checked={value[key]} onChange={next=>onChange({[key]:next})}/>
  </SettingRow>
  const moved=stored.client_secret_set&&needsSecret(value,stored)
  return <>
    <Panel title={t('OAuth2 login')} sub={t('Connects LinuxDo or the company’s own authorization service. When on, the login page shows its button.')} flush
      actions={<Toggle label={t('Enable OAuth2 login')} checked={value.enabled} disabled={!value.enabled&&!value.redirect_uri} onChange={enabled=>onChange({enabled})}/>}>
      {!value.enabled&&!value.redirect_uri&&<div className="setting-notes"><p className="warn">{t('BCE_PUBLIC_URL is not set. Set it and restart the service before enabling this login.')}</p></div>}
      {value.enabled&&<div className={reveal}>
      {text('name','Login name',t('e.g. Company SSO'),'Shown on the sign-in button.',true)}
      <SettingRow label={t('Callback URL')} hint={t('Register this address with the authorization service.')}>
        {value.redirect_uri?<div className="copy-field">
          <input className="setting-input" readOnly aria-label={t('Callback URL')} value={value.redirect_uri} onFocus={e=>e.target.select()}/>
          <button type="button" className="icon-button" aria-label={t(copied?'Copied':'Copy')} title={t(copied?'Copied':'Copy')} onClick={()=>copy(value.redirect_uri)}>{copied?<Check size={15}/>:<Copy size={15}/>}</button>
        </div>:<small className="setting-hint warn">{t('BCE_PUBLIC_URL is not set. Set it and restart the service before enabling this login.')}</small>}
      </SettingRow>
      {text('client_id','Client ID','')}
      <SettingRow label={t('Client Secret')} hint={t('Stored encrypted and never shown again.')} error={wrong('oauth_client_secret')} changed={changed('client_secret')}>
        <input className="setting-input" type="password" autoComplete="new-password" aria-label={t('Client Secret')} aria-invalid={!!wrong('oauth_client_secret')||undefined} value={value.client_secret} placeholder={stored.client_secret_set&&!moved?t('Set. Leave blank to keep it.'):''} onChange={e=>onChange({client_secret:e.target.value})}/>
        {moved&&!value.client_secret&&<small className="setting-hint warn">{t('The token address points to another server, so the secret must be entered again.')}</small>}
      </SettingRow>
      <SettingRow label={t('Client authentication')} hint={t('How the token request carries the client credentials.')} changed={changed('auth_style')}>
        <Segmented large value={value.auth_style} label={t('Client authentication')} onChange={v=>onChange({auth_style:v})} options={[['basic','HTTP Basic'],['post',t('Request body')]] as const}/>
      </SettingRow>
      {toggle('auto_create','Create accounts automatically','Opens an account at the first login. When off, only existing accounts with the same verified email can log in.')}
      {teams.length>0&&<SettingRow label={t('Team for new accounts')} hint={t('Joined as a member at the first login with this service.')} changed={changed('team')}>
        <Select field label={t('Team for new accounts')} value={value.team} options={[['',t('None')],...teams.map((v):[string,string]=>[v.id,v.name])]} onChange={team=>onChange({team})}/>
      </SettingRow>}
      {toggle('trust_email','Trust emails from this service','Matches existing accounts by email even when the service does not return email_verified as true. Enable it only if users cannot set their own email there; otherwise someone could sign in to another account, including an administrator’s.')}
      {toggle('only','Only allow this login','Turns off signup, and password and passkey login for everyone but administrators. People who are logged in and access tokens are not affected.',
        stored.unlinked>0?t('{n} accounts have never used this service. They can only log in if it opens or finds an account for them.',{n:stored.unlinked}):'')}
      </div>}
    </Panel>
    {value.enabled&&<Panel className={reveal} title={t('Service addresses and fields')} sub={t('Authorization code flow with PKCE; works with OpenID Connect services.')} flush>
      {text('authorize_url','Authorization URL','https://sso.example.com/oauth2/authorize')}
      {text('token_url','Token URL','https://sso.example.com/oauth2/token')}
      {text('userinfo_url','User info URL','https://sso.example.com/oauth2/userinfo')}
      {text('scopes','Scope','openid profile email','Separated by spaces.')}
      {text('id_field','User ID field','sub','A unique value that never changes. Use dots for nested fields, e.g. data.id.')}
      {text('username_field','Username field','preferred_username','Used to name new accounts.')}
      {text('email_field','Email field','email','Used only when the service returns email_verified as true or its emails are trusted.')}
    </Panel>}
  </>
}
