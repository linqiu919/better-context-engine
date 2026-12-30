import { useEffect, useState } from 'react'
import { Button, Input } from '@geist-ui/core'
import { Key } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { AuthConfig } from '../types'
import { useI18n } from '../i18n'
import type { AuthState } from '../nav'
import { LoginShell } from './LoginShell'
import { Turnstile } from './Turnstile'

// Whitelist of fixed OAuth error codes sent by the callbacks of
// /api/v1/auth/linuxdo and /api/v1/auth/oauth (sso_*).
// Arbitrary query strings are ignored to prevent URL text spoofing / phishing.
const OAUTH_ERRORS:Record<string,string>={
  not_configured:'linuxdo login is not configured',
  state_invalid:'login state validation failed, please retry',
  cancelled:'authorization was cancelled',
  provider_error:'failed to reach LinuxDo, please retry',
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
  session_failed:'failed to start the session, please retry',
}

export function Login({onLogin,onBack,onRegister,cfg,dark,toggleTheme}:{onLogin:(a:AuthState)=>void;onBack:()=>void;onRegister:()=>void;cfg:AuthConfig|null;dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  const [username,setUsername]=useState(''),[password,setPassword]=useState(''),[error,setError]=useState(''),[busy,setBusy]=useState(false)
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
  const submit=async(e:React.FormEvent)=>{
    // Enter in a field still submits while the button only shows `loading` or
    // `disabled`, so both guards live here. Success unmounts this screen.
    e.preventDefault()
    if(busy||(!!cfg?.turnstile_site_key&&!tsToken))return
    setBusy(true);setError('')
    try{onLogin(await api<AuthState>('/api/v1/auth/login',{method:'POST',...jsonBody({username,password,turnstile_token:tsToken})}))}
    catch(e){setError((e as Error).message);setTsToken('');setTsReset(v=>v+1);setBusy(false)}
  }
  return <LoginShell onBack={onBack} dark={dark} toggleTheme={toggleTheme} onSubmit={submit}>
    <span className="login-fields-title">{t('Sign in')}</span>
    <p className="login-hint">{t('Sign in with your console account.')}</p>
    <Input crossOrigin="" width="100%" autoComplete="username" value={username} onChange={e=>setUsername(e.target.value)}>{t('Username')}</Input>
    <Input.Password crossOrigin="" width="100%" autoComplete="current-password" value={password} onChange={e=>setPassword(e.target.value)}>{t('Password')}</Input.Password>
    {cfg?.turnstile_site_key&&<Turnstile siteKey={cfg.turnstile_site_key} dark={dark} onToken={tok=>{setTsToken(tok);if(tok&&error==='Human verification failed to load, please refresh and retry')setError('')}} onLoadError={()=>setError('Human verification failed to load, please refresh and retry')} resetSignal={tsReset}/>}
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    <Button htmlType="submit" type="secondary" className="brand-btn" width="100%" loading={busy} disabled={!!cfg?.turnstile_site_key&&!tsToken}>{t('Sign in')}</Button>
    {(cfg?.oauth_name||cfg?.linuxdo_enabled)&&<div className="login-divider"><span>{t('or')}</span></div>}
    {cfg?.oauth_name&&<a className="oauth-btn" href="/api/v1/auth/oauth"><Key size={16}/>{t('Sign in with {name}',{name:cfg.oauth_name})}</a>}
    {cfg?.linuxdo_enabled&&<a className="oauth-btn" href="/api/v1/auth/linuxdo"><img className="oauth-icon" src="/linuxdo.svg" alt="" aria-hidden="true"/>{t('Sign in with LinuxDo')}</a>}
    {cfg?.registration_enabled&&<p className="login-alt">{t('No account yet?')} <button type="button" className="login-link" onClick={onRegister}>{t('Create account')}</button></p>}
  </LoginShell>
}
