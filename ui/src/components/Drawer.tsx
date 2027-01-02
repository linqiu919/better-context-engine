import { X } from '../icons'
import { useI18n } from '../i18n'
import { useEscape } from '../hooks/useEscape'

// Drawer slides in from the right with the details of one entry of a list; foot
// holds what can be done with it.
export function Drawer({title,status,foot,onClose,children}:{title:string;status?:React.ReactNode;foot?:React.ReactNode;onClose:()=>void;children:React.ReactNode}){
  const {t}=useI18n()
  useEscape(()=>{if(!document.querySelector('.modal-backdrop'))onClose()}) // as in useDismiss
  return <div className="drawer-backdrop" onClick={onClose}><aside className="files-drawer" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()}>
    <header className="files-drawer-head"><div className="files-drawer-top">
      <div className="drawer-title"><h3>{title}</h3>{status}</div>
      <button type="button" className="drawer-close" onClick={onClose} title={t('Close')} aria-label={t('Close')}><X size={15}/></button>
    </div></header>
    <div className="files-drawer-body">{children}</div>
    {foot&&<div className="files-drawer-foot drawer-actions">{foot}</div>}
  </aside></div>
}
