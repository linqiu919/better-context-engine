import { useEffect, useState } from 'react'
import { Button } from '../components/Button'
import { Key, UserCheck } from '../icons'
import { api, jsonBody } from '../api'
import type { AuthConfig } from '../types'
import { useI18n } from '../i18n'
import { FieldError, TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need, needSecret } from '../lib/checks'
import type { AuthState } from '../nav'
import { LoginShell } from './LoginShell'
import { Turnstile } from './Turnstile'
import { passkeysUsable, signWithPasskey, type RequestOptions } from '../lib/passkey'

// Whitelist of fixed OAuth error codes sent by the login callback.
// Arbitrary query strings are ignored to prevent URL text spoofing / phishing.
const OAUTH_ERRORS:Record<string,string>={
  state_invalid:'login state validation failed, please retry',
  cancelled:'authorization was cancelled',
  account_restricted:'this LinuxDo account is not in good standing',
  trust_level:'LinuxDo trust level 1 or higher is required',
  account_disabled:'this account has been disabled',
  registration_disabled:'registration is disabled',
  account_create_failed:'failed to create the account, please retry',
  account_lookup_failed:'failed to look up the account, please retry',
  sso_not_configured:'this login method is not available',
  sso_provider_error:'failed to reach the authorization service, please retry',
  sso_profile_invalid:'the authorization service returned no user ID',
  sso_no_account:'no account matches this identity, please contact the administrator',
  sso_email_unverified:'the authorization service did not confirm that your email is verified, so it cannot be matched to an account; please contact the administrator',
  session_failed:'failed to start the session, please retry',
}

export function Login({invited,onLogin,onBack,onRegister,cfg,dark,toggleTheme}:{invited:boolean;onLogin:(a:AuthState)=>void;onBack:()=>void;onRegister:()=>void;cfg:AuthConfig|null;dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  const [username,setUsername]=useState(''),[password,setPassword]=useState(''),[error,setError]=useState(''),[busy,setBusy]=useState<false|'password'|'passkey'>(false)
  // Where the login service is the only way in, administrators still have theirs.
  const [asAdmin,setAsAdmin]=useState(false)
  const only=!!cfg?.oauth_only&&!asAdmin
  const [tsToken,setTsToken]=useState(''),[tsReset,setTsReset]=useState(0)
  // A failed OAuth round trip lands back here with a fixed code in oauth_error;
  // surface only whitelisted reasons and clean the URL.
  useEffect(()=>{
    const code=new URLSearchParams(location.search).get('oauth_error')
    if(code){
      if(Object.prototype.hasOwnProperty.call(OAUTH_ERRORS,code))setError(OAUTH_ERRORS[code])
      history.replaceState(null,'',location.pathname+location.hash)
    }
  },[])
  const check=useCheck({
    username:need(t,t('Username or email'),username),
    password:needSecret(t,t('Password'),password),
    human:!!cfg?.turnstile_site_key&&!tsToken&&t('Complete the human verification first.'),
  })
  const submit=async(e:React.FormEvent)=>{
    // Enter in a field still submits while the button only shows `loading`.
    // Success unmounts this screen.
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy('password');setError('')
    try{onLogin(await api<AuthState>('/api/v1/auth/login',{method:'POST',...jsonBody({username,password,turnstile_token:tsToken})}))}
    catch(e){setError((e as Error).message);setTsToken('');setTsReset(v=>v+1);setBusy(false)}
  }
  const passkey=passkeysUsable(cfg?.passkey_origin)
  const passkeySignIn=async()=>{
    if(busy)return
    setBusy('passkey');setError('')
    try{
      const credential=await signWithPasskey(await api<RequestOptions>('/api/v1/auth/passkey/options',{method:'POST'}))
      onLogin(await api<AuthState>('/api/v1/auth/passkey',{method:'POST',...jsonBody({credential})}))
    }catch(e){setError((e as Error).message);setBusy(false)}
  }
  const oauth=(primary:boolean)=><a className={`oauth-btn${primary?' primary':''}`} href="/api/v1/auth/oauth">{cfg!.oauth_linuxdo?<img className="oauth-icon" src="/linuxdo.svg" alt="" aria-hidden="true"/>:<Key size={16}/>}{t('Sign in with {name}',{name:/^[ -~]+$/.test(cfg!.oauth_name!)?` ${cfg!.oauth_name} `:cfg!.oauth_name!})}</a>
  if(only)return <LoginShell onBack={onBack} dark={dark} toggleTheme={toggleTheme} onSubmit={e=>e.preventDefault()}>
    <span className="login-fields-title">{t('Sign in')}</span>
    <p className="login-hint">{t(invited?'Sign in to accept the team invitation.':'Sign in to continue.')}</p>
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    {oauth(true)}
    <p className="login-alt"><button type="button" className="login-link" onClick={()=>{setAsAdmin(true);setError('')}}>{t('Sign in as an administrator')}</button></p>
  </LoginShell>
  return <LoginShell onBack={onBack} dark={dark} toggleTheme={toggleTheme} onSubmit={submit}>
    <span className="login-fields-title">{t('Sign in')}</span>
    <p className="login-hint">{t(asAdmin?'Only administrators can sign in with a password or passkey.':invited?'Sign in to accept the team invitation.':'Sign in with your console account.')}</p>
    <TextField label={t('Username or email')} autoComplete="username" value={username} onChange={setUsername} error={check.of('username')}/>
    <TextField secret label={t('Password')} autoComplete="current-password" value={password} onChange={setPassword} error={check.of('password')}/>
    {cfg?.turnstile_site_key&&<Turnstile siteKey={cfg.turnstile_site_key} dark={dark} onToken={tok=>{setTsToken(tok);if(tok&&error==='Human verification failed to load, please refresh and retry')setError('')}} onLoadError={()=>setError('Human verification failed to load, please refresh and retry')} resetSignal={tsReset}/>}
    <FieldError text={check.of('human')}/>
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    <Button htmlType="submit" type="secondary" className="brand-btn" width="100%" loading={busy==='password'} disabled={busy==='passkey'}>{t('Sign in')}</Button>
    {(cfg?.oauth_name||passkey)&&<div className="login-divider"><span>{t('or')}</span></div>}
    {passkey&&<button type="button" className="oauth-btn" disabled={!!busy} onClick={()=>void passkeySignIn()}><UserCheck size={16}/>{t('Sign in with a passkey')}</button>}
    {cfg?.oauth_name&&oauth(false)}
    {cfg?.registration_enabled&&<p className="login-alt">{t('No account yet?')} <button type="button" className="login-link" onClick={onRegister}>{t('Create account')}</button></p>}
  </LoginShell>
}
