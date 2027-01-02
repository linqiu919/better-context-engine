import { useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Select } from './Select'
import { Button } from './Button'
import { Download, Sparkles } from '../icons'
import { api, jsonBody } from '../api'
import type { MemoryList, MemoryReview, ProjectMemory } from '../types'
import { toast } from './Toasts'
import { useI18n } from '../i18n'
import { FieldError } from './Field'
import { useCheck } from '../hooks/useCheck'
import { needChoice } from '../lib/checks'
import type { BoardState } from '../hooks/useMemoryBoard'
import { useResource } from '../hooks/useResource'
import { formatRecent } from '../lib/format'
import { teamName } from '../lib/memories'
import { countText, newIn, tidyScopes, total } from '../lib/tidy'
import { Avatar } from './Avatar'
import { ExportMemories } from './ExportMemories'
import { Choice, FormModal } from './FormModal'
import { LoadError } from './LoadError'
import { SearchBox } from './SearchBox'
import { SettingRow, Toggle } from './SettingRow'
import { useEscape } from '../hooks/useEscape'

// MemoryActions are the search and the buttons beside the title of the memories.
export function MemoryActions({list,memories,board,disabled}:{list:MemoryList|null;memories:ProjectMemory[];board:BoardState;disabled:boolean}){
  const {t}=useI18n()
  const [exporting,setExporting]=useState(false)
  const running=list&&tidyScopes(list,memories).find(s=>s.last?.status==='running')?.last,off=!!list&&!list.organize.available
  return <>
    {memories.length>0&&board.shown!=='tidy'&&<SearchBox label={t('Search memories')} value={board.query} onChange={board.setQuery}/>}
    <span title={off?t('organizing memories is not available: no model is set up for it'):undefined}><Button auto scale={.7} icon={<Sparkles/>} disabled={!list||off||!memories.length} onClick={()=>running?board.setShown('tidy'):board.setOrganizing(true)}>
      {running?running.total?t('Organizing {done}/{total}',{done:running.done,total:running.total}):t('Organizing…'):t('AI organizing')}</Button></span>
    <Button auto scale={.7} icon={<Download/>} disabled={!memories.length} onClick={()=>setExporting(true)}>{t('Export')}</Button>
    <Button auto scale={.7} type="secondary" disabled={disabled} onClick={()=>board.setCreating(true)}>{t('Add memory')}</Button>
    {list&&exporting&&<ExportMemories list={list} memories={memories} onClose={()=>setExporting(false)}/>}
  </>
}

// OrganizeModal starts a run. It says which memories a model looks at; with
// several projects the user picks one.
export function OrganizeModal({list,memories,onClose,onStarted,onChanged}:{list:MemoryList;memories:ProjectMemory[];onClose:()=>void;onStarted:(review:MemoryReview)=>void;onChanged:()=>void}){
  const {t,language}=useI18n()
  const scopes=tidyScopes(list,memories),projects=[...new Map(scopes.map(s=>[s.project.id,s.project])).values()]
  const [about,setAbout]=useState(projects.length===1?projects[0].id:'')
  const own=scopes.filter(s=>s.project.id===about),managed=list.teams.some(v=>v.manager&&v.id===own[0]?.project.team_id)
  const [picked,setPicked]=useState<'team'|'me'|''>('')
  const team=own.length>1?picked?picked==='team':managed:!!own[0]?.team
  const scope=own.find(s=>s.team===team),running=scope?.last?.status==='running',fresh=scope?newIn(scope):0
  const {left,model}=list.organize
  const check=useCheck({about:needChoice(t,t('Project'),about)})
  // Weekly runs are for all projects of the user or the team.
  const of=team?list.teams.find(v=>v.id===own[0]?.project.team_id):undefined
  const [weekly,setWeekly]=useState<Record<string,boolean>>({})
  const every=weekly[of?.id||'']??(of?of.weekly:list.organize.weekly)
  const repeat=async(on:boolean)=>{
    const id=of?.id||'',put=(v:boolean)=>setWeekly(cur=>({...cur,[id]:v}))
    put(on)
    try{await api('/api/v1/memories/weekly',{method:'PUT',...jsonBody({team_id:id,on})});onChanged()}catch(e){put(!on);toast.error(e)}
  }
  const start=async()=>{
    const {review}=await api<{review:MemoryReview}>('/api/v1/memories/reviews',{method:'POST',...jsonBody({project:about,team})})
    onStarted(review)
  }
  return <FormModal title={t('AI organizing')} text={t('A model looks for memories that repeat or contradict each other, are out of date or hard to understand. It only suggests; you decide.')}
    submitLabel={t('Start')} check={check} disabled={!!about&&!scope||running||left===0} onClose={onClose} onSubmit={start}>
    {projects.length>1&&<div className="modal-field"><span>{t('Project')}</span><Select field label={t('Project')} invalid={!!check.of('about')} placeholder={t('Choose the project whose memories to organize')} value={about} options={projects.map(p=>[p.id,p.label])} onChange={v=>{setAbout(v);setPicked('')}}/><FieldError text={check.of('about')}/></div>}
    {own.length>1&&<Choice label={t('Memories')} value={team?'team':'me'} options={[['team',teamName(list,t,own[0].project.team_id)],['me',t('My own')]]} onChange={setPicked}/>}
    {scope&&<p className="tidy-scope">{running?t('these memories are already being organized')
      :scope.last?t(fresh?'{n} memories, {new} of them new since {when}.':'{n} memories, none new since {when}.',{n:scope.memories.length,new:fresh,when:formatRecent(scope.last.created_at,language)}):t('{n} memories, not organized yet.',{n:scope.memories.length})}</p>}
    <p className="modal-hint">{[left?t('{n} runs left today.',{n:left}):t('you have had memories organized often enough today; try again tomorrow'),model&&t('They are sent to {model}.',{model})].filter(Boolean).join(' ')}</p>
    {scope&&<div className="tidy-weekly"><SettingRow inline label={t('Organize every week')} hint={of?t('For all projects of {team}. It only suggests, and only looks at what has changed.',{team:of.name}):t('For all your own memories. It only suggests, and only looks at what has changed.')}>
      <Toggle label={t('Organize every week')} checked={every} disabled={!!of&&!of.manager} onChange={on=>void repeat(on)}/></SettingRow></div>}
  </FormModal>
}

// TidyHistory lists what earlier runs brought. All that was done after one run
// can be undone together.
export function TidyHistory({list,memories,project,onClose,onChanged}:{list:MemoryList;memories:ProjectMemory[];project:boolean;onClose:()=>void;onChanged:()=>void}){
  const {t,language}=useI18n()
  useEscape(onClose)
  const history=useResource(()=>api<{reviews:MemoryReview[];undo_days:number}>('/api/v1/memories/reviews'),[])
  const [busy,setBusy]=useState('')
  // A project page and the space of a team show only their own runs.
  const here=new Set(memories.map(m=>`${m.project_key}:${m.team_id||''}`)),reviews=history.data?.reviews.filter(r=>here.has(`${r.project_key}:${r.team_id||''}`)&&(r.source!=='weekly'||r.counts.length>0||r.status!=='done'))||[]
  const undo=async(r:MemoryReview)=>{
    setBusy(r.id)
    try{
      const {failed}=await api<{failed:{error:string}[]}>('/api/v1/memories/suggestions/undo',{method:'POST',...jsonBody({review:r.id})})
      if(failed.length)toast.error(t('{n} could not be undone: {reason}',{n:failed.length,reason:t(failed[0].error)}))
      history.reload();onChanged()
    }catch(e){toast.error(e)}finally{setBusy('')}
  }
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card wide" role="dialog" aria-modal="true" aria-label={t('Organizing history')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Organizing history')}</h3>
    <div className="modal-form">
      {history.data?reviews.length?<ul className="tidy-history">{reviews.map(r=>{
        const applied=total(r.counts,'applied'),recent=Date.now()-Date.parse(r.updated_at)<history.data!.undo_days*86400000
        return <li key={r.id}><Avatar user={{username:r.by||'?',avatar_url:r.avatar}}/>
          <div><b>{countText(r.counts,t)||t(r.status==='running'?'Organizing…':r.status==='failed'?'Stopped with an error':'Nothing to change')}</b>
            <small>{[formatRecent(r.created_at,language),r.source==='agent'?t('{name}, through an agent',{name:r.by}):r.source==='weekly'?t('Weekly run'):r.by,!project&&r.project,list.teams.length>0&&(r.team_id?teamName(list,t,r.team_id):t('My own'))].filter(Boolean).join(' · ')}</small>
            {(r.failed>0||r.status==='failed')&&<small className="warn">{t('Not all of it was looked at.')}{r.problem&&` ${t(r.problem)}`}</small>}</div>
          {applied>0&&<span>{t('{n} done',{n:applied})}</span>}
          {applied>0&&recent&&r.can_decide&&<Button auto scale={.62} loading={busy===r.id} disabled={!!busy} onClick={()=>void undo(r)}>{t('Undo all')}</Button>}</li>})}</ul>:<p className="modal-hint">{t('Nothing has been organized yet.')}</p>
      :history.error?<LoadError error={history.error} onRetry={history.reload}/>:<Loading/>}
    </div>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" autoFocus onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
}
