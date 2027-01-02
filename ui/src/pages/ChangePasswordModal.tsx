import { useState } from 'react'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import { useI18n } from '../i18n'
import { TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { needSecret, newPassword, sameAs } from '../lib/checks'
import { useEscape } from '../hooks/useEscape'

// ChangePasswordModal replaces the password; the current one confirms it. The
// account is signed out everywhere else, onChanged gets how many places.
export function ChangePasswordModal({username,onClose,onChanged}:{username:string;onClose:()=>void;onChanged:(signedOut:number)=>void}){
  const {t}=useI18n()
  const [password,setPassword]=useState(''),[next,setNext]=useState(''),[repeat,setRepeat]=useState('')
  const [busy,setBusy]=useState(false),[error,setError]=useState('')
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const check=useCheck({
    password:needSecret(t,t('Current password'),password),next:newPassword(t,t('New password'),next),
    repeat:sameAs(t,repeat,next),
  })
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{onChanged((await api<{signed_out:number}>('/api/v1/me/password',{method:'PUT',...jsonBody({password,new_password:next})})).signed_out)}
    catch(err){setError((err as Error).message);setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('Change password')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('Change password')}</h3>
    <p className="modal-hint">{t('Other devices are signed out. Passkeys and access tokens keep working.')}</p>
    <input type="text" autoComplete="username" value={username} readOnly hidden/>
    <div className="modal-form">
      <TextField secret autoFocus label={t('Current password')} autoComplete="current-password" value={password} onChange={setPassword} error={check.of('password')}/>
      <TextField secret label={t('New password')} placeholder={t('At least 10 characters.')} value={next} onChange={setNext} error={check.of('next')}/>
      <TextField secret label={t('Repeat the password')} value={repeat} onChange={setRepeat} error={check.of('repeat')}/>
    </div>
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Save')}</Button></div>
  </form></div>
}
