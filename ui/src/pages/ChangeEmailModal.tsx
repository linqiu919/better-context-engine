import { useState } from 'react'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { User } from '../types'
import { useI18n } from '../i18n'
import { TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need, needSecret } from '../lib/checks'
import { EmailField } from '../components/EmailField'
import { useEscape } from '../hooks/useEscape'

// ChangeEmailModal moves the account to a new address; the current password
// confirms it.
export function ChangeEmailModal({current,domains,onClose,onChanged}:{current?:string;domains:string[];onClose:()=>void;onChanged:(user:User)=>void}){
  const {t}=useI18n()
  const [email,setEmail]=useState(''),[password,setPassword]=useState('')
  const [busy,setBusy]=useState(false),[error,setError]=useState('')
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const check=useCheck({email:need(t,t('New email'),email),password:needSecret(t,t('Current password'),password)})
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{onChanged((await api<{user:User}>('/api/v1/me/email',{method:'PUT',...jsonBody({email,password})})).user)}
    catch(err){setError((err as Error).message);setBusy(false)}
  }
  const title=t(current?'Change email':'Add email')
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{title}</h3>
    {current&&<p className="modal-target">{current}</p>}
    <div className="modal-form">
      <EmailField domains={domains} label={t('New email')} error={check.of('email')} autoFocus onChange={setEmail}/>
      <TextField secret label={t('Current password')} autoComplete="current-password" value={password} onChange={setPassword} error={check.of('password')}/>
    </div>
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Save')}</Button></div>
  </form></div>
}
