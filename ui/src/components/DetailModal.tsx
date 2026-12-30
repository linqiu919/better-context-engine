import { useEffect } from 'react'
import { Button } from '@geist-ui/core'
import { useI18n } from '../i18n'

// DetailModal shows everything about one table row, whose cells cut off what
// does not fit: a name and its value per line.
export function DetailModal({title,rows,onClose}:{title:string;rows:[string,React.ReactNode][];onClose:()=>void}){
  const {t}=useI18n()
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card detail-modal" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()}>
    <h3>{title}</h3>
    <dl className="detail-list" tabIndex={0}>{rows.map(([name,value])=><div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}</dl>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
}
