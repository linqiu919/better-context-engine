import { useEffect, useState } from 'react'
import { Button } from '@geist-ui/core'
import { useI18n } from '../i18n'
import type { ProjectRow } from '../types'
import type { IdleBranch } from '../lib/idleBranches'

// IdleBranchesModal deletes several idle branches in one go. Every branch
// starts out checked; `remove` deletes one of them. A failure stops the run
// and leaves the remaining branches listed.
export function IdleBranchesModal({branches,rowKey,remove,onClose}:{branches:IdleBranch[];rowKey:(p:ProjectRow)=>string;remove:(p:ProjectRow)=>Promise<void>;onClose:()=>void}){
  const {t}=useI18n()
  const [skipped,setSkipped]=useState<Set<string>>(()=>new Set())
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const cancel=()=>{if(!busy)onClose()}
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const picked=branches.filter(b=>!skipped.has(rowKey(b.project)))
  const toggle=(key:string)=>setSkipped(cur=>{const next=new Set(cur);if(!next.delete(key))next.add(key);return next})
  const confirm=async()=>{
    setBusy(true);setError('')
    try{
      for(const b of picked)await remove(b.project)
      onClose()
    }catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Clean up unused branches')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Clean up unused branches')}</h3>
    <p className="modal-text">{t('Only the index in BCE is deleted; your local code and Git branches are untouched. A branch is indexed again on its next search.')}</p>
    <ul className="idle-list">{branches.map(({project:p,days})=>{
      const key=rowKey(p)
      return <li key={key}><label>
        <input type="checkbox" checked={!skipped.has(key)} disabled={busy} onChange={()=>toggle(key)}/>
        <span><strong title={p.branch}>{p.branch}</strong><small>{p.name}{p.worktree&&' · worktree'}</small></span>
        <em>{t('{n}d unused',{n:days})}</em>
      </label></li>
    })}</ul>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="error" loading={busy} disabled={!picked.length} onClick={()=>void confirm()}>{t('Delete {n}',{n:picked.length})}</Button></div>
  </div></div>
}
