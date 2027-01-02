import { useState } from 'react'
import { Button } from './Button'
import { api, jsonBody } from '../api'
import type { Release } from '../nav'
import { useI18n } from '../i18n'
import { Markdown } from '../Markdown'
import { useCopy } from '../hooks/useCopy'
import { TextSwap } from './TextSwap'
import { useEscape } from '../hooks/useEscape'

const COMMANDS='docker compose pull bce\ndocker compose up -d bce'

// UpdateDialog tells an administrator about a newer version and how to get it.
// BCE does not update itself.
export function UpdateDialog({update,version,onClose,onSkipped}:{update:Release;version?:string;onClose:()=>void;onSkipped:()=>void}){
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  useEscape(onClose)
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
