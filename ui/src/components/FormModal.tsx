import { useEffect, useState } from 'react'
import { Button } from '@geist-ui/core'
import { useI18n } from '../i18n'

// FormModal is a dialog with fields. While onSubmit runs it cannot be closed,
// and what goes wrong is shown above the buttons; the caller closes it.
export function FormModal({title,target,text,submitLabel,disabled,wide,onClose,onSubmit,children}:{title:string;target?:string;text?:string;submitLabel:string;disabled?:boolean;wide?:boolean;onClose:()=>void;onSubmit:()=>Promise<void>;children:React.ReactNode}){
  const {t}=useI18n()
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const cancel=()=>{if(!busy)onClose()}
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||disabled)return
    setBusy(true);setError('')
    try{await onSubmit()}catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className={`modal-card${wide?' wide':''}`} role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{title}</h3>
    {target&&<p className="modal-target">{target}</p>}
    {text&&<p className="modal-text">{text}</p>}
    <div className="modal-form">{children}</div>
    {error&&<p className="form-error" role="alert">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={disabled}>{submitLabel}</Button></div>
  </form></div>
}

// Choice is a row of buttons of which one is picked.
export function Choice<T extends string>({label,value,options,onChange}:{label:string;value:T;options:readonly (readonly [T,string])[];onChange:(v:T)=>void}){
  return <div className="modal-field"><span>{label}</span>
    <div className="purge-days scope-choice" role="radiogroup" aria-label={label}>{options.map(([key,text])=><button key={key} type="button" role="radio" aria-checked={value===key} className={value===key?'active':''} onClick={()=>onChange(key)}>{text}</button>)}</div>
  </div>
}
