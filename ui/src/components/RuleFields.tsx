import { useEffect, useRef, useState } from 'react'
import { Select } from './Select'
import { api, jsonBody } from '../api'
import type { DevRule, RuleList, RuleProject, RuleSettings, RuleStatus } from '../types'
import { useI18n } from '../i18n'
import { useCheck, type Check } from '../hooks/useCheck'
import { FieldError } from './Field'
import { TRIGGERS, TRIGGER_KEYS, cleanRule, defaultTarget, emptyRule, ruleProblems, scopeName, targetBody, targets, type Target } from '../lib/rules'
import { Choice, FormModal } from './FormModal'

export function TargetSelect({list,value,onChange}:{list:RuleList;value:Target;onChange:(v:Target)=>void}){
  const {t}=useI18n()
  return <Select field label={t('For whom')} value={value} options={targets(list,t)} onChange={onChange}/>
}

// RuleFields edits what a rule says and when it is given.
export function RuleFields({value,check,onChange}:{value:RuleSettings;check:Check;onChange:(v:RuleSettings)=>void}){
  const {t}=useI18n()
  const set=(change:Partial<RuleSettings>)=>onChange({...value,...change})
  const list=(v?:string[])=>(v||[]).join('\n')
  const bad=(key:string)=>!!check.of(key)||undefined
  return <>
    <label className="modal-field"><span>{t('Title')}</span><input className="rule-input" value={value.title} maxLength={80} autoFocus placeholder={t('What must be done, in one sentence')} aria-invalid={bad('title')} onChange={e=>set({title:e.target.value})}/><FieldError text={check.of('title')}/></label>
    <label className="modal-field"><span>{t('Text')}<em>{t('optional')}</em></span><textarea className="rule-input" rows={5} value={value.body} maxLength={4000} placeholder={t('Details, values and examples an agent can follow')} onChange={e=>set({body:e.target.value})}/></label>
    <div className="modal-field"><span>{t('When it is given')}</span>
      <div className="rule-triggers" role="radiogroup" aria-label={t('When it is given')}>{TRIGGER_KEYS.map(key=><button key={key} type="button" role="radio" aria-checked={value.trigger===key} className={`t-${key}`} onClick={()=>set({trigger:key})}><b>{t(TRIGGERS[key][0])}</b><small>{t(TRIGGERS[key][1])}</small></button>)}</div>
      {value.trigger==='topic'&&<textarea className="rule-input" rows={3} aria-label={t('Tasks it is for')} aria-invalid={bad('topics')} value={list(value.topics)} placeholder={t('How somebody would describe such a task, one per line, e.g.\nadd a new API endpoint')} onChange={e=>set({topics:e.target.value.split('\n')})}/>}
      {value.trigger==='files'&&<textarea className="rule-input mono" rows={3} spellCheck={false} aria-label={t('File patterns')} aria-invalid={bad('paths')} value={list(value.paths)} placeholder={t('One pattern per line, e.g.\nmigrations/**\n**/*.tsx')} onChange={e=>set({paths:e.target.value.split('\n')})}/>}
      <FieldError text={check.of('topics')||check.of('paths')}/>
    </div>
    <Choice label={t('How binding it is')} value={value.must?'must':'should'} options={[['must',t('Must be followed')],['should',t('Recommended')]]} onChange={v=>set({must:v==='must'})}/>
    <label className="modal-field"><span>{t('Reason')}<em>{t('optional')}</em></span><textarea className="rule-input" rows={2} value={value.reason||''} maxLength={500} onChange={e=>set({reason:e.target.value})}/></label>
  </>
}

// RuleEditor writes a new rule or changes one. When an existing rule says much
// the same, the first attempt only shows it.
export function RuleEditor({list,rule,project,teamID,onClose,onSaved}:{list:RuleList;rule?:DevRule;project?:RuleProject;teamID?:string;onClose:()=>void;onSaved:(rule:DevRule)=>void}){
  const {t}=useI18n()
  const [value,setValue]=useState<RuleSettings>(rule||emptyRule)
  const [target,setTarget]=useState<Target>(()=>defaultTarget(list,project,teamID))
  const [status,setStatus]=useState<RuleStatus>('active')
  const [similar,setSimilar]=useState<DevRule[]>([])
  const check=useCheck(ruleProblems(t,value))
  const found=useRef<HTMLDivElement>(null)
  useEffect(()=>{if(similar.length)found.current?.scrollIntoView({block:'nearest'})},[similar])
  const change=(v:RuleSettings)=>{setValue(v);setSimilar([])}
  const save=async()=>{
    const body={...cleanRule(value),force:similar.length>0}
    const saved=rule?await api<{rule?:DevRule;similar?:DevRule[]}>(`/api/v1/rules/${rule.id}`,{method:'PATCH',...jsonBody({...body,version:rule.version})})
      :await api<{rule?:DevRule;similar?:DevRule[]}>('/api/v1/rules',{method:'POST',...jsonBody({...body,...targetBody(target),status})})
    if(saved.rule){onSaved(saved.rule);return}
    setSimilar(saved.similar||[])
    throw new Error('there is already a similar rule; compare them before saving')
  }
  return <FormModal wide title={t(rule?'Edit rule':'New rule')} submitLabel={t(similar.length?'Save anyway':'Save')} check={check} onClose={onClose} onSubmit={save}>
    {!rule&&<div className="modal-field"><span>{t('For whom')}</span><TargetSelect list={list} value={target} onChange={v=>{setTarget(v);setSimilar([])}}/></div>}
    <RuleFields value={value} check={check} onChange={change}/>
    {!rule&&<Choice label={t('After saving')} value={status} options={[['active',t('In force at once')],['draft',t('Keep as a draft')]]} onChange={setStatus}/>}
    {similar.length>0&&<div className="rule-similar" ref={found}><span>{t('Similar rules')}</span>{similar.map(r=><div key={r.id} className={`t-${r.trigger}`}><b>{r.title}</b><small>{scopeName(r,list,t)}</small>{r.body&&<p>{r.body}</p>}</div>)}</div>}
  </FormModal>
}
