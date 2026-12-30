import { useEffect, useState } from 'react'
import { Button, Input } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import type { AuthConfig } from '../types'
import { useI18n } from '../i18n'
import type { AuthState } from '../nav'
import { EmailField } from '../components/EmailField'
import { LoginShell } from './LoginShell'
import { Turnstile } from './Turnstile'

export function Register({onLogin,onBack,cfg,dark,toggleTheme}:{onLogin:(a:AuthState)=>void;onBack:()=>void;cfg:AuthConfig|null;dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  const [username,setUsername]=useState(''),[email,setEmail]=useState(''),[code,setCode]=useState('')
  const [password,setPassword]=useState(''),[confirm,setConfirm]=useState('')
  const [error,setError]=useState(''),[notice,setNotice]=useState(''),[busy,setBusy]=useState(false)
  const [sending,setSending]=useState(false),[countdown,setCountdown]=useState(0)
  const [tsToken,setTsToken]=useState(''),[tsReset,setTsReset]=useState(0)
  // The send cooldown and "code sent" note belong to one address; editing
  // the email starts over.
  useEffect(()=>{setCountdown(0);setNotice('')},[email])
  useEffect(()=>{if(countdown<=0)return;const timer=setTimeout(()=>setCountdown(v=>v-1),1000);return()=>clearTimeout(timer)},[countdown])
  // Turnstile tokens are single-use: both sending a code and submitting the
  // form consume one, so request a fresh token after each server call.
  const consumeToken=()=>{setTsToken('');setTsReset(v=>v+1)}
  const sendCode=async()=>{
    if(sending||busy||countdown>0||!email||(!!cfg?.turnstile_site_key&&!tsToken))return
    setSending(true);setError('');setNotice('')
    try{await api('/api/v1/auth/register/send-code',{method:'POST',...jsonBody({email,turnstile_token:tsToken})});setNotice('Code sent');setCountdown(60)}
    catch(e){setError((e as Error).message)}
    finally{consumeToken();setSending(false)}
  }
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||sending||(!!cfg?.turnstile_site_key&&!tsToken))return
    if(password!==confirm){setError('Passwords do not match');return}
    // Success unmounts this screen, so busy is only cleared on failure.
    setBusy(true);setError('');setNotice('')
    try{onLogin(await api<AuthState>('/api/v1/auth/register',{method:'POST',...jsonBody({username,email,code,password,confirm_password:confirm,turnstile_token:tsToken})}))}
    catch(e){setError((e as Error).message);consumeToken();setBusy(false)}
  }
  return <LoginShell onBack={onBack} dark={dark} toggleTheme={toggleTheme} onSubmit={submit}>
    <span className="login-fields-title">{t('Create account')}</span>
    <p className="login-hint">{t('Create your BCE account with a verified email.')}</p>
    <Input crossOrigin="" width="100%" autoComplete="username" value={username} onChange={e=>setUsername(e.target.value)}>{t('Username')}</Input>
    <EmailField domains={cfg?.email_domains||[]} label={t('Email')} onChange={setEmail}/>
    <div className="code-row">
      <Input crossOrigin="" width="100%" autoComplete="one-time-code" value={code} onChange={e=>setCode(e.target.value)}>{t('Verification code')}</Input>
      <Button auto className="code-btn" onClick={sendCode} disabled={sending||busy||countdown>0||!email||(!!cfg?.turnstile_site_key&&!tsToken)} loading={sending}>{countdown>0?`${countdown}s`:t('Send code')}</Button>
    </div>
    <Input.Password crossOrigin="" width="100%" autoComplete="new-password" value={password} onChange={e=>setPassword(e.target.value)}>{t('Password')}</Input.Password>
    <Input.Password crossOrigin="" width="100%" autoComplete="new-password" value={confirm} onChange={e=>setConfirm(e.target.value)}>{t('Confirm password')}</Input.Password>
    {cfg?.turnstile_site_key&&<Turnstile siteKey={cfg.turnstile_site_key} dark={dark} onToken={tok=>{setTsToken(tok);if(tok&&error==='Human verification failed to load, please refresh and retry')setError('')}} onLoadError={()=>setError('Human verification failed to load, please refresh and retry')} resetSignal={tsReset}/>}
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    {notice&&!error&&<p className="form-notice" role="status">{t(notice)}</p>}
    <Button htmlType="submit" type="secondary" className="brand-btn" width="100%" loading={busy} disabled={!!cfg?.turnstile_site_key&&!tsToken}>{t('Create account')}</Button>
    <p className="login-alt">{t('Already have an account?')} <button type="button" className="login-link" onClick={onBack}>{t('Sign in')}</button></p>
  </LoginShell>
}
