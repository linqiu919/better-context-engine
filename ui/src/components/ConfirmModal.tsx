import { Button } from './Button'
import { useI18n } from '../i18n'
import { useEscape } from '../hooks/useEscape'

// ConfirmModal is the styled replacement for window.confirm (which is banned
// in this console): same .modal-* visual language as the announcement popup,
// with Escape/backdrop dismissal and a busy-guarded confirm action.
export function ConfirmModal({title,target,text,confirmLabel,danger,busy,error,onCancel,onConfirm}:{title:string;target?:string;text:string;confirmLabel:string;danger?:boolean;busy?:boolean;error?:string;onCancel:()=>void;onConfirm:()=>void}){
  const {t}=useI18n()
  useEscape(onCancel,busy)
  const cancel=()=>{if(!busy)onCancel()}
  return <div className="modal-backdrop" onClick={cancel}><div className="modal-card" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()}>
    <h3>{title}</h3>
    {target&&<p className="modal-target">{target}</p>}
    <p className="modal-text">{text}</p>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type={danger?'error':'secondary'} loading={busy} onClick={onConfirm}>{confirmLabel}</Button></div>
  </div></div>
}
