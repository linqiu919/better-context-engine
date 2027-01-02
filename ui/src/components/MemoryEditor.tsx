import { useEffect, useRef, useState } from 'react'
import { Select } from './Select'
import { api, jsonBody } from '../api'
import type { MemoryKind, MemoryList, ProjectMemory, RuleProject } from '../types'
import { useI18n } from '../i18n'
import { FieldError } from './Field'
import { useCheck } from '../hooks/useCheck'
import { need, needChoice } from '../lib/checks'
import { KINDS, KIND_KEYS, parsePlaces, placeText, teamName, visibleTo } from '../lib/memories'
import { Choice, FormModal } from './FormModal'

export function SimilarMemories({memories,list}:{memories:ProjectMemory[];list:MemoryList}){
  const {t}=useI18n()
  const found=useRef<HTMLDivElement>(null)
  useEffect(()=>{found.current?.scrollIntoView({block:'nearest'})},[])
  return <div className="rule-similar" ref={found}><span>{t('Similar memories')}</span>{memories.map(m=><div key={m.id} className={`k-${m.kind}`}><b>{m.title}</b><small>{visibleTo(m,list,t)}</small>{m.body&&<p>{m.body}</p>}</div>)}</div>
}

// MemoryEditor writes a new memory or changes one. When an existing memory says
// much the same, the first attempt only shows it.
export function MemoryEditor({list,memory,project,teamID,onClose,onSaved}:{list:MemoryList;memory?:ProjectMemory;project?:RuleProject;teamID?:string;onClose:()=>void;onSaved:(memory:ProjectMemory)=>void}){
  const {t}=useI18n()
  const [value,setValue]=useState(()=>({kind:memory?.kind||'decision' as MemoryKind,title:memory?.title||'',body:memory?.body||'',reason:memory?.reason||'',code:memory?placeText(memory):''}))
  const [about,setAbout]=useState(()=>{const own=teamID?list.projects.filter(p=>p.team_id===teamID):list.projects;return project?.id||(own.length===1?own[0].id:'')})
  const [shared,setShared]=useState(!!teamID)
  const [similar,setSimilar]=useState<ProjectMemory[]>([])
  const team=list.projects.find(p=>p.id===about)?.team_id
  const set=(change:Partial<typeof value>)=>{setValue(cur=>({...cur,...change}));setSimilar([])}
  const check=useCheck({about:!memory&&needChoice(t,t('Project'),about),title:need(t,t('Title'),value.title),reason:need(t,t('Reason'),value.reason)})
  const save=async()=>{
    const body={...value,code:parsePlaces(value.code),force:similar.length>0}
    const saved=await api<{memory?:ProjectMemory;similar?:ProjectMemory[]}>(memory?`/api/v1/memories/${memory.id}`:'/api/v1/memories',
      memory?{method:'PATCH',...jsonBody({...body,version:memory.version})}:{method:'POST',...jsonBody({...body,project:about,team:shared&&!!team})}).catch((e:Error)=>{
      const files=/^not found in the project's code: (.*)$/.exec(e.message)?.[1]
      throw files?new Error(t('Not found in the project’s code: {files}',{files})):e
    })
    if(saved.memory){onSaved(saved.memory);return}
    setSimilar(saved.similar||[])
    throw new Error('there is already a similar memory; compare them before saving')
  }
  return <FormModal wide title={t(memory?'Edit memory':'Add memory')} submitLabel={t(similar.length?'Save anyway':'Save')} check={check} onClose={onClose} onSubmit={save}>
    {!memory&&!project&&<div className="modal-field"><span>{t('Project')}</span><Select field label={t('Project')} invalid={!!check.of('about')} placeholder={t('Choose the project it is about')} value={about} options={list.projects.map(p=>[p.id,p.label])} onChange={v=>{setAbout(v);setSimilar([])}}/><FieldError text={check.of('about')}/></div>}
    <div className="modal-field"><span>{t('Kind')}</span>
      <div className="rule-triggers" role="radiogroup" aria-label={t('Kind')}>{KIND_KEYS.map(key=><button key={key} type="button" role="radio" aria-checked={value.kind===key} className={`k-${key}`} onClick={()=>set({kind:key})}><b>{t(KINDS[key][0])}</b><small>{t(KINDS[key][1])}</small></button>)}</div></div>
    <label className="modal-field"><span>{t('Title')}</span><input className="rule-input" value={value.title} maxLength={80} autoFocus placeholder={t('What to know, in one sentence')} aria-invalid={!!check.of('title')||undefined} onChange={e=>set({title:e.target.value})}/><FieldError text={check.of('title')}/></label>
    <label className="modal-field"><span>{t('What to do')}<em>{t('optional')}</em></span><textarea className="rule-input" rows={3} value={value.body} maxLength={500} onChange={e=>set({body:e.target.value})}/></label>
    <label className="modal-field"><span>{t('Reason')}</span><textarea className="rule-input" rows={2} value={value.reason} maxLength={300} placeholder={t('Why it is so, which the code does not tell')} aria-invalid={!!check.of('reason')||undefined} onChange={e=>set({reason:e.target.value})}/><FieldError text={check.of('reason')}/></label>
    <label className="modal-field"><span>{t('Code it is about')}<em>{t('optional')}</em></span><textarea className="rule-input mono" rows={2} spellCheck={false} value={value.code} placeholder={t('One place per line, e.g.\ninternal/pay/retry.go:12-30')} onChange={e=>set({code:e.target.value})}/>
      <small className="modal-hint">{t('When these lines change, the memory is marked so you can check it.')}</small></label>
    {!memory&&team&&<Choice label={t('Visible to')} value={shared?'team':'me'} options={[['team',teamName(list,t,team)],['me',t('Only me')]]} onChange={v=>{setShared(v==='team');setSimilar([])}}/>}
    {similar.length>0&&<SimilarMemories memories={similar} list={list}/>}
  </FormModal>
}
