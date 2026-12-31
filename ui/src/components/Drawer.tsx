import { useEffect } from 'react'
import { X } from '../icons'
import { useI18n } from '../i18n'

// Drawer slides in from the right with the details of one entry of a list.
export function Drawer({title,status,onClose,children}:{title:string;status?:React.ReactNode;onClose:()=>void;children:React.ReactNode}){
  const {t}=useI18n()
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  return <div className="drawer-backdrop" onClick={onClose}><aside className="files-drawer" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()}>
    <header className="files-drawer-head"><div className="files-drawer-top">
      <div className="drawer-title"><h3>{title}</h3>{status}</div>
      <button type="button" className="drawer-close" onClick={onClose} title={t('Close')} aria-label={t('Close')}><X size={15}/></button>
    </div></header>
    <div className="files-drawer-body">{children}</div>
  </aside></div>
}
