import { useEffect, useState } from 'react'
import { Input } from '@geist-ui/core'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { AuthConfig } from '../types'
import { useI18n } from '../i18n'
import { FieldError, TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need, newPassword, sameAs, userName } from '../lib/checks'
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
  const human=!!cfg?.turnstile_site_key&&!tsToken&&t('Complete the human verification first.'),mail=need(t,t('Email'),email)
  const check=useCheck({
    username:userName(t,username),email:mail,code:need(t,t('Verification code'),code),
    password:newPassword(t,t('Password'),password),confirm:sameAs(t,confirm,password),human,
  })
  // Asking for a code takes the address only.
  const send=useCheck({email:mail,human})
  const consumeToken=()=>{setTsToken('');setTsReset(v=>v+1)}
  const sendCode=async()=>{
    if(sending||busy||countdown>0||!send.ok())return
    setSending(true);setError('');setNotice('')
    try{await api('/api/v1/auth/register/send-code',{method:'POST',...jsonBody({email,turnstile_token:tsToken})});setNotice('Code sent');setCountdown(60)}
    catch(e){setError((e as Error).message)}
    finally{consumeToken();setSending(false)}
  }
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||sending||!check.ok())return
    // Success unmounts this screen, so busy is only cleared on failure.
    setBusy(true);setError('');setNotice('')
    try{onLogin(await api<AuthState>('/api/v1/auth/register',{method:'POST',...jsonBody({username,email,code,password,confirm_password:confirm,turnstile_token:tsToken})}))}
    catch(e){setError((e as Error).message);consumeToken();setBusy(false)}
  }
  return <LoginShell onBack={onBack} dark={dark} toggleTheme={toggleTheme} onSubmit={submit}>
    <span className="login-fields-title">{t('Create account')}</span>
    <p className="login-hint">{t('Create your BCE account with a verified email.')}</p>
    <TextField label={t('Username')} autoComplete="username" value={username} onChange={setUsername} error={check.of('username')}/>
    <EmailField domains={cfg?.email_domains||[]} label={t('Email')} error={check.of('email')||send.of('email')} onChange={setEmail}/>
    <div className={check.of('code')?'field bad':'field'}><div className="code-row">
      <Input crossOrigin="" width="100%" autoComplete="one-time-code" aria-invalid={!!check.of('code')||undefined} value={code} onChange={e=>setCode(e.target.value)}>{t('Verification code')}</Input>
      <Button auto className="code-btn" onClick={sendCode} disabled={sending||busy||countdown>0} loading={sending}>{countdown>0?`${countdown}s`:t('Send code')}</Button>
    </div><FieldError text={check.of('code')}/></div>
    <TextField secret label={t('Password')} value={password} onChange={setPassword} error={check.of('password')}/>
    <TextField secret label={t('Confirm password')} value={confirm} onChange={setConfirm} error={check.of('confirm')}/>
    {cfg?.turnstile_site_key&&<Turnstile siteKey={cfg.turnstile_site_key} dark={dark} onToken={tok=>{setTsToken(tok);if(tok&&error==='Human verification failed to load, please refresh and retry')setError('')}} onLoadError={()=>setError('Human verification failed to load, please refresh and retry')} resetSignal={tsReset}/>}
    <FieldError text={check.of('human')||send.of('human')}/>
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    {notice&&!error&&<p className="form-notice" role="status">{t(notice)}</p>}
    <Button htmlType="submit" type="secondary" className="brand-btn" width="100%" loading={busy}>{t('Create account')}</Button>
    <p className="login-alt">{t('Already have an account?')} <button type="button" className="login-link" onClick={onBack}>{t('Sign in')}</button></p>
  </LoginShell>
}
