import { Button } from './Button'
import { useI18n } from '../i18n'
import { useEscape } from '../hooks/useEscape'

// DetailModal shows everything about one table row, whose cells cut off what
// does not fit: a name and its value per line.
export function DetailModal({title,rows,onClose}:{title:string;rows:[string,React.ReactNode][];onClose:()=>void}){
  const {t}=useI18n()
  useEscape(onClose)
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card detail-modal" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()}>
    <h3>{title}</h3>
    <dl className="detail-list" tabIndex={0}>{rows.map(([name,value])=><div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}</dl>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
}
