import { Button } from './Button'
import { BookOpen, Brain, Building, Users } from '../icons'
import { useI18n } from '../i18n'
import type { NewsItem, ReleaseNews } from '../lib/releases'
import { useSite } from './Site'
import { useEscape } from '../hooks/useEscape'

const ICONS={rules:BookOpen,memory:Brain,team:Users,company:Building}

// UpgradeNote tells in the corner that the server was upgraded. It waits until
// it is answered; the server remembers that for the account.
export function UpgradeNote({releases,onOpen,onClose}:{releases:ReleaseNews[];onOpen:()=>void;onClose:()=>void}){
  const {t}=useI18n()
  return <div className="upgrade-note" role="status">
    <strong>{t('Updated to {v}',{v:releases[0].version})}</strong>
    <p>{t(releases[0].summary)}</p>
    <p>{t('Your projects, tokens and MCP configurations keep working.')}</p>
    <div><Button auto scale={.7} type="secondary" onClick={onOpen}>{t('What’s new')}</Button>
      <button type="button" className="text-link" onClick={onClose}>{t('Got it')}</button></div>
  </div>
}

// NewsDialog presents releases, newest first: what is new as cards with a way
// in, then what changed, then what an upgrade means for the reader.
export function NewsDialog({releases,admin,onNavigate,onClose}:{releases:ReleaseNews[];admin:boolean;onNavigate:(path:string)=>void;onClose:()=>void}){
  const {t}=useI18n()
  const {github_url}=useSite()
  useEscape(onClose)
  const mine=<T extends NewsItem>(items:T[])=>items.filter(i=>admin||!i.admin)
  const list=(title:string,items:NewsItem[])=>items.length>0&&<><h5>{t(title)}</h5><dl>{items.map(i=><div key={i.title}><dt>{t(i.title)}</dt><dd>{t(i.text)}</dd></div>)}</dl></>
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card wide news-dialog" role="dialog" aria-modal="true" aria-label={t('What’s new')} onClick={e=>e.stopPropagation()}>
    <h3>{t('What’s new')}</h3>
    <div className="modal-form">{releases.map(r=><section key={r.version}>
      <h4>{r.version}</h4>
      {mine(r.features).length>0&&<><h5>{t('New features')}</h5><ul className="news-cards">{mine(r.features).map(f=>{const Mark=ICONS[f.icon];return <li key={f.title}>
        <Mark size={18}/><strong>{t(f.title)}</strong><p>{t(f.text)}</p>
        {f.path&&<button type="button" className="text-link" onClick={()=>{onClose();onNavigate(f.path!)}}>{t(f.action||'View')}</button>}
      </li>})}</ul></>}
      {list('Improvements',mine(r.changes))}
      {list('About this upgrade',mine(r.upgrade))}
    </section>)}</div>
    <div className="modal-actions">{github_url&&<Button auto scale={.8} onClick={()=>window.open(`https://github.com/linqiu919/better-context-engine/releases/tag/${encodeURIComponent(releases[0].version)}`,'_blank','noopener')}>{t('Full release notes')}</Button>}
      <Button auto scale={.8} type="secondary" onClick={onClose}>{t('Got it')}</Button></div>
  </div></div>
}
