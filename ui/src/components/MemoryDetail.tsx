import { useEffect, useState } from 'react'
import { Button } from '@geist-ui/core'
import { X } from '../icons'
import { api, jsonBody } from '../api'
import type { MemoryDetail as Detail, MemoryList, ProjectMemory } from '../types'
import { useI18n } from '../i18n'
import { formatDate, formatRecent } from '../lib/format'
import { KINDS, notice, placeText, teamName, visibleTo } from '../lib/memories'
import { prefersReducedMotion } from '../lib/motion'
import { Avatar } from './Avatar'
import { ConfirmModal } from './ConfirmModal'
import { FormModal } from './FormModal'
import { CodeView } from './MemoryCode'
import { SimilarMemories } from './MemoryEditor'

// MemoryDetail stands beside the list: the code the memory is about and what
// changed in it, what it says and why, and what people found out since.
export function MemoryDetail({detail,list,project,onClose,onEdit,onChanged,onGone}:{detail:Detail;list:MemoryList;project:boolean;onClose:()=>void;onEdit:()=>void;onChanged:()=>void;onGone:()=>void}){
  const {t,language}=useI18n()
  const {memory:m,old_code}=detail,versions=detail.versions||[],wrong=(detail.flags||[]).filter(f=>f.verdict==='outdated')
  const [busy,setBusy]=useState('')
  const [error,setError]=useState('')
  const [settled,setSettled]=useState(false)
  const [asking,setAsking]=useState<'delete'|'wrong'|null>(null)
  const [note,setNote]=useState('')
  const [similar,setSimilar]=useState<ProjectMemory[]>([])
  const [version,setVersion]=useState(0)
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!document.querySelector('.modal-backdrop'))onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  const send=<T,>(path:string,body:unknown)=>api<T>(`/api/v1/memories/${m.id}/${path}`,{method:'POST',...jsonBody(body)})
  const run=async(what:string,work:()=>Promise<unknown>,done=onChanged)=>{
    if(busy)return
    setBusy(what);setError('')
    try{await work();done()}catch(e){setError(t((e as Error).message));setAsking(null)}finally{setBusy('')}
  }
  // Taking the code as right runs once over it before the marks are gone.
  const confirm=()=>run('confirm',async()=>{
    await send(m.can_edit?'status':'flag',m.can_edit?{status:'active'}:{verdict:'correct'})
    if(m.can_edit&&m.check&&!prefersReducedMotion()){setSettled(true);await new Promise(r=>window.setTimeout(r,780))}
  })
  const share=()=>run('share',async()=>{
    const {similar}=await send<{similar?:ProjectMemory[]}>('share',{share:true,force:!!shownSimilar})
    if(similar){setSimilar(similar);throw new Error('the team already has a similar memory; compare them before sharing')}
  })
  const shownSimilar=similar.length>0
  const keep=()=>run('keep',()=>send('share',{share:false}),m.mine?onChanged:onGone)
  const up=notice(m),archived=m.status==='archived',owner=m.can_edit&&!m.team_id
  const team=list.projects.find(p=>p.id===m.project_id)?.team_id,toCheck=m.can_edit&&!archived&&(m.status!=='active'||m.wrong>0||!!m.check&&m.check.state!=='same')
  const button=(key:string,label:string,act:()=>void,main=false)=><Button auto scale={.7} type={main?'secondary':'default'} loading={busy===key} onClick={act}>{t(label)}</Button>
  return <aside className={`rule-detail memory-detail k-${m.kind}`} role="dialog" aria-label={m.title}>
    <header><em>{t(KINDS[m.kind][0])}</em>{!project&&<span>{m.project}</span>}
      {(archived||up||m.check)&&<span className="state"><i className={`status-dot ${archived?'':up?up.todo?'warn':'':'ok'}`}/>{t(archived?'Archived':up?up.text:'Same as the code')}</span>}
      <button type="button" className="drawer-close" onClick={onClose} title={t('Close')} aria-label={t('Close')} autoFocus><X size={15}/></button></header>
    <div className="rule-detail-body">
      <h2>{m.title}</h2>
      {m.share_state&&!archived&&(owner||m.can_review)&&<div className="memory-share">
        <p>{owner?m.share_state==='suggested'?t('An agent thinks {team} could use this too.',{team:teamName(list,t,m.share_team_id)}):t('{team} can see it once an administrator agrees.',{team:teamName(list,t,m.share_team_id)})
          :t('{name} wants to share this with {team}.',{name:m.author,team:teamName(list,t,m.share_team_id)})}</p>
        {(!owner||m.share_state==='suggested')&&button('share',shownSimilar?'Share anyway':'Share',()=>void share(),true)}
        {button('keep',!owner?'Do not share':m.share_state==='suggested'?'Only for me':'Withdraw',()=>void keep())}
      </div>}
      {shownSimilar&&<SimilarMemories memories={similar} list={list}/>}
      {m.check?.anchors?.map((at,i)=><CodeView key={`${at.path}:${i}`} at={at} old={at.state==='changed'?old_code[i]:undefined} settled={settled}/>)}
      {!m.check&&!!m.anchors?.length&&<p className="memory-places">{placeText(m)}</p>}
      {m.check?.state==='gone'&&<p className="rule-fix">{t('The files are not in the project any more.')}</p>}
      {m.body&&<p className="memory-body">{m.body}</p>}
      <p className="memory-why">{m.reason}</p>
      {wrong.length>0&&<div className="memory-wrong">{wrong.map((f,i)=><p key={i}><b>{t('{name} finds it outdated',{name:f.username})}</b>{f.note}<small>{formatRecent(f.created_at,language)}</small></p>)}</div>}
      <dl className="memory-facts">
        <dt>{t('Saved by')}</dt><dd><Avatar user={{username:m.author||'?',avatar_url:m.avatar}}/>{m.author||'—'}{m.source==='agent'&&<small>{t('through an agent')}</small>}</dd>
        <dt>{t('Visible to')}</dt><dd>{visibleTo(m,list,t)}</dd>
        <dt>{t('Last confirmed')}</dt><dd>{m.status==='pending'?t('Not yet'):<>{formatRecent(m.confirmed_at,language)}{m.confirmed_by==='agent'&&<small>{t('by an agent')}</small>}</>}</dd>
        <dt>{t('Last 30 days')}</dt><dd>{m.uses?t('Given {n} times',{n:m.uses.toLocaleString('en')}):t('Not given')}</dd>
      </dl>
      {versions.length>1&&<><h3>{t('Versions')}</h3>
        <ol className="rule-versions">{versions.map((v,i)=><li key={v.version}>
          <button type="button" aria-expanded={version===v.version} disabled={i===0} onClick={()=>setVersion(cur=>cur===v.version?0:v.version)}><b>{t('Version {n}',{n:v.version})}</b><span>{v.changed_by||'—'}</span><small>{formatDate(v.created_at,language)}</small></button>
          {version===v.version&&<div className="rule-old"><strong>{v.title}</strong><small>{t(KINDS[v.kind][0])}</small><p>{[v.body,v.reason,placeText(v)].filter(Boolean).join('\n')}</p></div>}
        </li>)}</ol></>}
    </div>
    {(m.can_edit||!m.can_review||error)&&<footer>{error&&<p className="form-error" role="alert">{error}</p>}
      {archived?m.can_edit&&<>{button('confirm','Restore',()=>void confirm(),true)}<button type="button" className="text-link danger" onClick={()=>setAsking('delete')}>{t('Delete')}</button></>
      :m.can_edit?<>{toCheck&&button('confirm',m.status==='pending'?'Confirm':'Still right',()=>void confirm(),true)}{button('edit',toCheck?'Rewrite':'Edit',onEdit,!toCheck)}
        {owner&&team&&!m.share_state&&!toCheck&&button('share',shownSimilar?'Share anyway':'Share with the team',()=>void share())}
        <button type="button" className="text-link" disabled={!!busy} onClick={()=>void run('archive',()=>send('status',{status:'archived'}))}>{t('Archive')}</button></>
      :m.can_review?null:m.my_verdict==='outdated'?<>{button('confirm','Still right',()=>void confirm())}<span className="memory-hint">{t('Your agents no longer get it.')}</span></>
      :button('wrong','Mark as outdated',()=>setAsking('wrong'))}</footer>}
    {asking==='delete'&&<ConfirmModal title={t('Delete memory')} target={m.title} text={t('Its versions and counts are erased too. An archived memory is not given to agents either.')} confirmLabel={t('Delete')} danger busy={!!busy} onCancel={()=>setAsking(null)} onConfirm={()=>void run('delete',()=>api(`/api/v1/memories/${m.id}`,{method:'DELETE'}),onGone)}/>}
    {asking==='wrong'&&<FormModal title={t('Mark as outdated')} target={m.title} text={t('Your agents no longer get it. The team’s administrators see your note and decide for the others.')} submitLabel={t('Mark')} onClose={()=>setAsking(null)} onSubmit={async()=>{await send('flag',{verdict:'outdated',note});setAsking(null);setNote('');onChanged()}}>
      <label className="modal-field"><span>{t('What is wrong')}<em>{t('optional')}</em></span><textarea className="rule-input" rows={3} maxLength={300} autoFocus value={note} onChange={e=>setNote(e.target.value)}/></label></FormModal>}
  </aside>
}
