import { useEffect, useState } from 'react'
import { Button } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import type { Release } from '../nav'
import { useI18n } from '../i18n'
import { Markdown } from '../Markdown'
import { useCopy } from '../hooks/useCopy'
import { TextSwap } from './TextSwap'

const COMMANDS='docker compose pull bce\ndocker compose up -d bce'

// UpdateDialog tells an administrator about a newer version and how to get it.
// BCE does not update itself.
export function UpdateDialog({update,version,onClose,onSkipped}:{update:Release;version?:string;onClose:()=>void;onSkipped:()=>void}){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  const skip=async()=>{
    setBusy(true);setError('')
    try{await api('/api/v1/admin/update/skip',{method:'POST',...jsonBody({version:update.version})});onSkipped()}
    catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  const title=t('Update to {v}',{v:update.version})
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card update-dialog" role="dialog" aria-modal="true" aria-label={title} onClick={e=>e.stopPropagation()}>
    <h3>{title}</h3>
    <p className="modal-text">{t('Current version: {v}. Check the release notes for configuration changes first.',{v:version||'—'})}</p>
    {update.notes&&<div className="update-notes"><Markdown source={update.notes}/></div>}
    <pre className="update-commands">{COMMANDS}</pre>
    <p className="modal-hint">{t('Back up the database first. If BCE_IMAGE_TAG is pinned, change it to {v}.',{v:update.version.replace(/^v/,'')})}</p>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} type="abort" className="skip" loading={busy} onClick={()=>void skip()}>{t('Skip this version')}</Button>
      <Button auto scale={.8} onClick={()=>window.open(update.url,'_blank','noopener')}>{t('Release notes')}</Button>
      <Button auto scale={.8} type="secondary" onClick={()=>copy(COMMANDS)}><TextSwap text={copied?t('Copied'):t('Copy commands')}/></Button></div>
  </div></div>
}

// UpgradeNote greets an account once after its server moved to the new layout.
const NOTE_KEY='bce-layout-note'
export function UpgradeNote({version}:{version?:string}){
  const {t}=useI18n()
  const [open,setOpen]=useState(()=>!localStorage.getItem(NOTE_KEY))
  if(!open)return null
  const close=()=>{localStorage.setItem(NOTE_KEY,'1');setOpen(false)}
  return <div className="upgrade-note" role="status">
    <strong>{t('Updated to {v}',{v:version||'—'})}</strong>
    <p>{t('The menu is shorter. Your projects, tokens and settings are all still here.')}</p>
    <div><Button auto scale={.7} onClick={()=>{window.open(`https://github.com/linqiu919/better-context-engine/releases/tag/${encodeURIComponent(version||'')}`,'_blank','noopener');close()}}>{t('See what changed')}</Button>
    <button type="button" className="text-link" onClick={close}>{t('Got it')}</button></div>
  </div>
}
