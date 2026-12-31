import { useEffect, useState } from 'react'
import { Button } from '@geist-ui/core'
import { X } from '../icons'
import { api, jsonBody } from '../api'
import type { DevRule, RuleDetail as Detail, RuleList, RuleProject, RuleStatus } from '../types'
import { useI18n } from '../i18n'
import { Markdown } from '../Markdown'
import { formatDate, formatDay } from '../lib/format'
import { TRIGGERS, scopeName } from '../lib/rules'
import { ConfirmModal } from './ConfirmModal'

const DAYS=30
// The server counts by Beijing calendar days.
const lastDays=()=>Array.from({length:DAYS},(_,i)=>new Date(Date.now()+8*3600000-(DAYS-1-i)*86400000).toISOString().slice(0,10))

// idle: in force for a week and not given once in 30 days, so its condition is
// probably wrong.
export const idle=(r:DevRule)=>r.status==='active'&&r.trigger!=='manual'&&!r.uses&&Date.now()-Date.parse(r.created_at)>7*86400000

export function MustMark({must}:{must:boolean}){
  const {t}=useI18n()
  return <span className={`rule-must${must?' on':''}`}>{t(must?'Must':'Should')}</span>
}

// RuleDetail stands beside the list: when the rule is given, its text, why it
// exists, how often it was used and how it changed.
export function RuleDetail({detail,list,project,onClose,onEdit,onChanged,onDeleted}:{detail:Detail;list:RuleList;project?:RuleProject;onClose:()=>void;onEdit:()=>void;onChanged:()=>void;onDeleted:()=>void}){
  const {t,language}=useI18n()
  const {rule,versions,uses}=detail
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const [deleting,setDeleting]=useState(false)
  const [version,setVersion]=useState(0)
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!document.querySelector('.modal-backdrop'))onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  const run=async(work:()=>Promise<unknown>,done:()=>void)=>{
    if(busy)return
    setBusy(true);setError('')
    try{await work();done()}catch(e){setError(t((e as Error).message));setDeleting(false)}finally{setBusy(false)}
  }
  const setStatus=(status:RuleStatus)=>run(()=>api(`/api/v1/rules/${rule.id}/status`,{method:'POST',...jsonBody({status})}),onChanged)
  const days=lastDays(),most=Math.max(1,...days.map(d=>uses[d]||0))
  const next:RuleStatus=rule.status==='active'?'disabled':'active'
  return <aside className={`rule-detail t-${rule.trigger}`} role="dialog" aria-label={rule.title}>
    <header><MustMark must={rule.must}/><span>{scopeName(rule,list,t,project)}</span>{rule.status!=='active'&&<span>{t(rule.status==='draft'?'Draft':'Turned off')}</span>}
      <button type="button" className="drawer-close" onClick={onClose} title={t('Close')} aria-label={t('Close')} autoFocus><X size={15}/></button></header>
    <div className="rule-detail-body">
      <h2>{rule.title}</h2>
      {project&&rule.scope!=='project'&&<p className="rule-note">{t(rule.scope==='user'?'This rule also applies to your other projects.':'This rule also applies to other projects.')}</p>}
      <div className="rule-when"><strong>{t(TRIGGERS[rule.trigger][0])}<small>{t(TRIGGERS[rule.trigger][1])}</small></strong>
        {rule.trigger==='topic'&&<ul>{rule.topics?.map(v=><li key={v}>{language==='zh'?`“${v}”`:`"${v}"`}</li>)}</ul>}
        {rule.trigger==='files'&&<ul>{rule.paths?.map(v=><li key={v}><code>{v}</code></li>)}</ul>}
      </div>
      {idle(rule)&&<p className="rule-fix">{t(rule.trigger==='topic'?'Not given once in 30 days. The descriptions may be too far from how tasks are worded.':rule.trigger==='files'?'Not given once in 30 days. The files may have moved, so check the patterns.':'Not given once in 30 days. No client has worked on these projects.')}</p>}
      {rule.body&&<div className="rule-text"><Markdown source={rule.body}/></div>}
      {rule.reason&&<><h3>{t('Reason')}</h3><p>{rule.reason}</p></>}
      {rule.origin&&<><h3>{t('Source')}</h3><p>{t(rule.origin)}</p></>}
      {rule.status==='active'&&<><h3>{t('Given {n} times in 30 days',{n:rule.uses.toLocaleString('en')})}</h3>
        {rule.uses>0&&<div className="rule-days">{days.map(d=><i key={d} className={uses[d]?'':'none'} style={{height:`${(uses[d]||0)/most*100}%`}} title={`${formatDay(d,language)} · ${uses[d]||0}`}/>)}</div>}</>}
      <h3>{t('Versions')}</h3>
      <ol className="rule-versions">{versions.map((v,i)=><li key={v.version}>
        <button type="button" aria-expanded={version===v.version} disabled={i===0} onClick={()=>setVersion(cur=>cur===v.version?0:v.version)}><b>{t('Version {n}',{n:v.version})}</b><span>{v.changed_by||'—'}</span><small>{formatDate(v.created_at,language)}</small></button>
        {version===v.version&&<div className="rule-old"><strong>{v.title}</strong><small>{[t(TRIGGERS[v.trigger][0]),...(v.trigger==='files'?v.paths:v.trigger==='topic'?v.topics:[])||[]].join(' · ')}</small>{v.body&&<p>{v.body}</p>}</div>}
      </li>)}</ol>
    </div>
    {(rule.can_edit||error)&&<footer>{error&&<p className="form-error" role="alert">{error}</p>}
      {rule.can_edit&&<><Button auto scale={.7} type={rule.status==='active'?'secondary':'default'} onClick={onEdit}>{t('Edit')}</Button>
        <Button auto scale={.7} type={rule.status==='active'?'default':'secondary'} loading={busy&&!deleting} onClick={()=>void setStatus(next)}>{t(next==='disabled'?'Turn off':rule.status==='draft'?'Publish':'Turn on again')}</Button>
        <button type="button" className="text-link danger" onClick={()=>setDeleting(true)}>{t('Delete')}</button></>}</footer>}
    {deleting&&<ConfirmModal title={t('Delete rule')} target={rule.title} text={t('Its versions and counts are erased too. Turn it off instead to keep them.')} confirmLabel={t('Delete')} danger busy={busy} onCancel={()=>setDeleting(false)} onConfirm={()=>void run(()=>api(`/api/v1/rules/${rule.id}`,{method:'DELETE'}),onDeleted)}/>}
  </aside>
}
