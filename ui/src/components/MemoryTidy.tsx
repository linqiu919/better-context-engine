import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Sparkles } from '../icons'
import { Button } from './Button'
import { api, jsonBody } from '../api'
import type { MemoryContent, MemoryList, MemorySuggestion, ProjectMemory, RuleSettings } from '../types'
import { toast } from './Toasts'
import { useI18n } from '../i18n'
import { FieldError } from './Field'
import { useCheck } from '../hooks/useCheck'
import { need } from '../lib/checks'
import { formatRecent } from '../lib/format'
import { KINDS, notice, teamName } from '../lib/memories'
import { prefersReducedMotion } from '../lib/motion'
import { TRIGGERS } from '../lib/rules'
import { ACTIONS, actionName, codeOf, countText, reasonOf, ribbons, suggestionsOf, tidyScopes } from '../lib/tidy'
import { Avatar } from './Avatar'
import { Empty } from './Empty'
import { FormModal } from './FormModal'
import { MiniCode } from './MemoryCode'
import { TidyHistory } from './OrganizeMemories'

type State=''|'applied'|'ignored'
// Item is a suggestion with the memories as they were when it was made: what
// has been decided stays in sight, to look at and to go back.
type Item={suggestion:MemorySuggestion;from:ProjectMemory[];state:State;kept?:string}
type Outcome={done:string[];failed:{id:string;error:string}[]}
const BATCH=100

// MemoryTidy goes through what a model suggests: the list on the left, and what
// goes in and what comes of it on the right.
export function MemoryTidy({list,memories,project,onOrganize,onOpen,onChanged,onRules}:{list:MemoryList;memories:ProjectMemory[];project:boolean;onOrganize:()=>void;onOpen:(id:string)=>void;onChanged:()=>void;onRules:()=>void}){
  const {t,language}=useI18n()
  const [decided,setDecided]=useState<Record<string,Item>>({})
  const [picked,setPicked]=useState('')
  const [batch,setBatch]=useState<string[]|null>(null)
  const [busy,setBusy]=useState('')
  const [history,setHistory]=useState(false)
  const items=useMemo(()=>{
    const byID=new Map(memories.map(m=>[m.id,m])),open=suggestionsOf(list,memories)
    const waiting=open.map(suggestion=>decided[suggestion.id]?.state?decided[suggestion.id]:{suggestion,from:suggestion.memories.map(m=>byID.get(m.id)!),state:'' as State})
    return [...waiting,...Object.values(decided).filter(i=>!open.some(s=>s.id===i.suggestion.id))].sort((a,b)=>b.suggestion.created_at.localeCompare(a.suggestion.created_at)||a.suggestion.id.localeCompare(b.suggestion.id))
  },[list,memories,decided])
  const several=!project&&new Set(items.map(i=>i.from[0].project_id)).size>1
  const todo=items.filter(i=>!i.state),shown=items.find(i=>i.suggestion.id===picked)||todo[0]||items[0]
  // The next one to decide comes after the one shown, then from the top.
  const after=(skip?:Set<string>)=>{const at=shown?items.indexOf(shown):-1;return [...items.slice(at+1),...items.slice(0,at+1)].find(i=>!i.state&&!skip?.has(i.suggestion.id))}
  const able=(i:Item)=>!i.state&&i.suggestion.can_decide&&i.suggestion.action!=='conflict'
  const scopes=tidyScopes(list,memories),running=scopes.find(s=>s.last?.status==='running')?.last,broken=scopes.find(s=>s.last?.status==='failed')?.last
  const last=scopes.map(s=>s.last).filter(r=>r&&r.status!=='running').sort((a,b)=>b!.created_at.localeCompare(a!.created_at))[0]
  // The run that ended while the page was open says what it brought.
  const [watched,setWatched]=useState('')
  useEffect(()=>{if(running)setWatched(running.id)},[running])
  const finished=scopes.find(s=>s.last?.id===watched&&s.last.status==='done')?.last

  const settle=async(what:string,targets:Item[],state:State,more:{results?:MemoryContent[];keep?:string}={})=>{
    if(busy)return ''
    setBusy(what)
    const done=new Set<string>(),failed:Outcome['failed']=[]
    let problem=''
    // What the batches before a failed one did still counts.
    try{
      for(let i=0;i<targets.length;i+=BATCH){
        const ids=targets.slice(i,i+BATCH).map(v=>v.suggestion.id)
        const out=await api<Outcome>(`/api/v1/memories/suggestions/${state?'decide':'undo'}`,{method:'POST',...jsonBody(state?{ids,apply:state==='applied',...more}:{ids})})
        out.done.forEach(id=>done.add(id));failed.push(...out.failed)
      }
    }catch(e){problem=(e as Error).message}
    const hit=targets.filter(v=>done.has(v.suggestion.id))
    // Going on by itself is for what leaves nothing to look at.
    const next=what==='ignore'&&hit.length?after(done):shown
    setPicked(next?.suggestion.id||'');setBatch(cur=>problem&&cur?cur.filter(id=>!done.has(id)):null)
    setDecided(cur=>({...cur,...Object.fromEntries(hit.map(v=>[v.suggestion.id,{...v,state,kept:more.keep,suggestion:more.results&&state?{...v.suggestion,results:more.results}:v.suggestion}]))}))
    problem=problem||(failed.length>1?t('{n} did not work: {reason}',{n:failed.length,reason:t(failed[0].error)}):failed[0]?.error||'')
    setBusy('')
    // An edited suggestion stays open with what went wrong.
    if(problem&&more.results)return problem
    if(problem)toast.error(problem)
    onChanged();if(hit.some(v=>v.suggestion.action==='rule'))onRules()
    return problem
  }
  const toggle=(id:string)=>setBatch(cur=>cur&&(cur.includes(id)?cur.filter(v=>v!==id):[...cur,id]))
  const chosen=items.filter(i=>batch?.includes(i.suggestion.id)),many=items.filter(able)
  return <div className="tidy">
    {running?<div className="idle-bar tidy-run" role="status"><i style={{width:`${running.total?running.done/running.total*100:0}%`}}/><p><strong>{t('Organizing the memories of {project}…',{project:running.project})}</strong> {t('You can leave this page; suggestions show up here.')}</p>{running.total>0&&<span>{running.done}/{running.total}</span>}</div>
    :broken&&<div className="idle-bar"><i className="status-dot warn"/><p><strong>{t('Not all memories of {project} were looked at.',{project:broken.project})}</strong> {t(broken.problem||'Run it again: only what is left is looked at.')}</p><div><Button auto scale={.7} disabled={!list.organize.available} onClick={onOrganize}>{t('Organize again')}</Button></div></div>}
    {!running&&finished&&shown&&<div className="idle-bar" role="status"><i className="status-dot ok"/><p><strong>{t('Organized the memories of {project}.',{project:finished.project})}</strong> {finished.counts.length?t('New suggestions: {list}.',{list:countText(finished.counts,t)}):t('There is nothing new to suggest.')}</p></div>}
    {!shown?running?null:<><Empty icon={Sparkles} title={t(last?'Nothing to decide.':'Not organized yet.')} text={last?t(last.total||last.counts.length?'Last organized {when}.':'Last organized {when}: nothing was new or changed.',{when:formatRecent(last.created_at,language)}):t(list.organize.available?'A model finds what repeats, contradicts or is out of date. You decide what happens.':'organizing memories is not available: no model is set up for it')}/>
      {last&&<div className="center-action"><button type="button" className="text-link" onClick={()=>setHistory(true)}>{t('Organizing history')}</button></div>}</>
    :<div className="tidy-grid">
      <div className="tidy-list">
        <header>{batch?<><Button auto scale={.62} type="secondary" loading={busy==='apply-many'} disabled={!chosen.length||!!busy} onClick={()=>void settle('apply-many',chosen,'applied')}>{t('Do {n}',{n:chosen.length})}</Button>
            <Button auto scale={.62} disabled={!chosen.length||!!busy} loading={busy==='ignore-many'} onClick={()=>void settle('ignore-many',chosen,'ignored')}>{t('Ignore')}</Button><button type="button" className="text-link" onClick={()=>setBatch(null)}>{t('Cancel')}</button></>
          :<><span>{todo.length?t('{n} to decide',{n:todo.length}):t('All decided')}</span>{many.length>1&&<button type="button" className="text-link" onClick={()=>setBatch(many.map(i=>i.suggestion.id))}>{t('Several at once')}</button>}<button type="button" className="text-link" onClick={()=>setHistory(true)}>{t('History')}</button></>}</header>
        <ol>{items.map(i=>{const s=i.suggestion;return <li key={s.id} className={`k-${i.from[0].kind}${i===shown?' on':''}${i.state?' settled':''}`}>
          {batch&&<input type="checkbox" aria-label={i.from[0].title} checked={batch.includes(s.id)} disabled={!able(i)} onChange={()=>toggle(s.id)}/>}
          <button type="button" aria-current={i===shown||undefined} onClick={()=>{setPicked(s.id)}}><em className={i.state||undefined}>{i.state==='ignored'?t('Ignored'):i.state?t(ACTIONS[s.action][2]):actionName(s,t)}</em>{several&&<small>{i.from[0].project}</small>}<b>{i.from[0].title}</b></button></li>})}</ol>
      </div>
      <Stage key={shown.suggestion.id} item={shown} list={list} busy={busy} more={todo.length>0} onOpen={onOpen}
        onApply={more=>settle('apply',[shown],'applied',more)} onIgnore={()=>void settle('ignore',[shown],'ignored')} onUndo={()=>void settle('undo',[shown],'')} onNext={()=>{setPicked(after()!.suggestion.id)}}/>
    </div>}
    {history&&<TidyHistory list={list} memories={memories} project={project} onClose={()=>setHistory(false)} onChanged={()=>{setDecided({});onChanged();onRules()}}/>}
  </div>
}

// Decide answers with what went wrong, if anything did.
type Decide=(more?:{results?:MemoryContent[];keep?:string})=>Promise<string>
function Stage({item,list,busy,more,onOpen,onApply,onIgnore,onUndo,onNext}:{item:Item;list:MemoryList;busy:string;more:boolean;onOpen:(id:string)=>void;onApply:Decide;onIgnore:()=>void;onUndo:()=>void;onNext:()=>void}){
  const {t,language}=useI18n()
  const {suggestion:s,from,state}=item,conflict=s.action==='conflict'
  const [holds,setHolds]=useState(item.kept||'')
  const [editing,setEditing]=useState(false)
  const flow=useRef<HTMLDivElement>(null),before=useRef(state)
  const [lines,setLines]=useState<{w:number;h:number;paths:ReturnType<typeof ribbons>}>()
  const cards=(row:string)=>[...flow.current?.querySelectorAll<HTMLElement>(`.${row} > *`)||[]]
  useLayoutEffect(()=>{
    const el=flow.current;if(!el)return
    const draw=()=>{
      const box=(c:HTMLElement)=>({x:c.offsetLeft,y:c.offsetTop,w:c.offsetWidth,h:c.offsetHeight})
      setLines({w:el.clientWidth,h:el.clientHeight,paths:ribbons(cards('tidy-from').map(box),cards('tidy-to').map(box))})
    }
    draw()
    const watch=new ResizeObserver(draw);watch.observe(el)
    return()=>watch.disconnect()
  },[s])
  // What goes in flies to what comes of it, or sinks away when nothing does.
  useLayoutEffect(()=>{
    const was=before.current;before.current=state
    if(was===state||was==='ignored'||state==='ignored'||prefersReducedMotion())return
    const to=cards('tidy-to')
    cards('tidy-from').forEach((el,i)=>{
      if(conflict&&from[i].id===(item.kept||holds))return
      const x=to.length?to.reduce((n,c)=>n+c.offsetLeft+c.offsetWidth/2,0)/to.length-el.offsetLeft-el.offsetWidth/2:0,y=to.length?to[0].offsetTop-el.offsetTop:90
      const end=`translate(${x}px,${y}px)${to.length===1?'':' scale(.86)'}`
      el.animate([{transform:'none',opacity:1},{transform:end,opacity:to.length===1?1:.5,offset:.78},{transform:end,opacity:0}],{duration:680,delay:i*70,easing:'cubic-bezier(.5,0,.2,1)',fill:'backwards',direction:state?'normal':'reverse'})
    })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  },[state])
  const results=s.results||[],team=s.action==='share'&&teamName(list,t,list.projects.find(p=>p.id===from[0].project_id)?.team_id)
  const button=(key:string,label:string,act:()=>void,main=false,disabled=false)=><Button auto scale={.7} type={main?'secondary':'default'} loading={busy===key} disabled={disabled||!!busy&&busy!==key} onClick={act}>{t(label)}</Button>
  return <section className={`tidy-stage ${state}`} aria-label={from[0].title}>
    <header><p>{reasonOf(s,t)}{conflict&&!state&&<small>{t('Pick the one that holds; the others go to the archive.')}</small>}{s.action==='archive'&&<small>{t('Agents no longer get it; you can restore it any time.')}</small>}</p>
      <div>{state?<><span className="state"><i className={`status-dot${state==='applied'?' ok':''}`}/>{t(state==='applied'?ACTIONS[s.action][2]:'Ignored')}</span>{s.can_decide&&button('undo','Undo',onUndo)}{more&&button('next','Next one',onNext,true)}</>
        :s.can_decide?<>{button('ignore','Ignore',onIgnore)}{results.length>0&&button('edit','Edit',()=>setEditing(true))}{button('apply',ACTIONS[s.action][1],()=>void onApply(conflict?{keep:holds}:undefined),true,conflict&&!holds)}</>
        :<span className="memory-hint">{t('The team’s owner and administrators decide.')}</span>}</div></header>
    <div className="tidy-flow" ref={flow}>
      {lines&&<svg className="memory-ribbons" aria-hidden="true" viewBox={`0 0 ${lines.w} ${lines.h}`}>{lines.paths.map((p,i)=><path key={i} className={`k-${from[p.from].kind}`} d={p.d}/>)}</svg>}
      <div className={`tidy-from${from.length>2?' many':''}`} role={conflict?'radiogroup':undefined} aria-label={conflict?t('The one that holds'):undefined}>{from.map(m=>{const up=notice(m),kept=conflict&&m.id===(item.kept||holds)
        return <button key={m.id} type="button" data-item={m.id} className={`memory-card tidy-card k-${m.kind}${kept?' kept':''}`} disabled={!!state} {...conflict?{role:'radio','aria-checked':kept}:{}} onClick={()=>conflict?s.can_decide&&setHolds(m.id):onOpen(m.id)}>
          <Content content={m} from={[m]}/>
          <span className="memory-meta"><Avatar user={{username:m.author||'?',avatar_url:m.avatar}}/><em>{t(KINDS[m.kind][0])}</em><span className="memory-of">{m.author}</span>
            <span className={`rule-uses${up?.todo?' warn':''}`}>{conflict&&s.keep===m.id?t('More likely, says the model'):up?t(up.text):t('Confirmed {when}',{when:formatRecent(m.confirmed_at,language)})}</span></span></button>})}</div>
      {(results.length>0||s.rule||team)&&<div className="tidy-to">
        {results.map((r,i)=><div key={i} className={`memory-card tidy-card k-${r.kind}`}><Content content={r} from={from}/><span className="memory-meta"><em>{t(KINDS[r.kind][0])}</em></span></div>)}
        {s.rule&&<div className="memory-card tidy-card k-rule"><b>{s.rule.title}</b>{s.rule.body&&<span className="memory-do">{s.rule.body}</span>}{s.rule.reason&&<span className="tidy-why">{s.rule.reason}</span>}<span className="memory-meta"><em>{t('Rule')}</em><span className="memory-of">{whenText(s.rule,t)}</span></span></div>}
        {team&&<div className={`memory-card tidy-card k-${from[0].kind}`}><Content content={from[0]} from={from}/><span className="memory-meta"><em>{t(KINDS[from[0].kind][0])}</em><span className="memory-of">{t('Visible to {team}',{team})}</span></span></div>}
      </div>}
    </div>
    {editing&&<EditResults action={ACTIONS[s.action][1]} results={results} onClose={()=>setEditing(false)} onSubmit={async next=>{const problem=await onApply({results:next});if(problem)throw new Error(problem);setEditing(false)}}/>}
  </section>
}

const whenText=(r:RuleSettings,t:(key:string)=>string)=>[t(TRIGGERS[r.trigger][0]),...(r.trigger==='topic'?r.topics:r.trigger==='files'?r.paths:[])||[]].join(' · ')

// Content is a memory in full, to decide about it.
function Content({content:m,from}:{content:MemoryContent;from:ProjectMemory[]}){
  const at=codeOf(m,from)
  return <>{at&&<MiniCode at={at}/>}<b>{m.title}</b>{m.body&&<span className="memory-do">{m.body}</span>}<span className="tidy-why">{m.reason}</span></>
}

function EditResults({action,results,onClose,onSubmit}:{action:string;results:MemoryContent[];onClose:()=>void;onSubmit:(results:MemoryContent[])=>Promise<void>}){
  const {t}=useI18n()
  const [value,setValue]=useState(results)
  const check=useCheck(Object.fromEntries(value.flatMap((r,i)=>[[`title${i}`,need(t,t('Title'),r.title)],[`reason${i}`,need(t,t('Reason'),r.reason)]])))
  const set=(at:number,change:Partial<MemoryContent>)=>setValue(cur=>cur.map((r,i)=>i===at?{...r,...change}:r))
  return <FormModal wide title={t('Edit the suggestion')} submitLabel={t(action)} check={check} onClose={onClose} onSubmit={()=>onSubmit(value)}>
    {value.map((r,i)=><fieldset key={i} className="tidy-edit">{value.length>1&&<legend>{i+1}</legend>}
      <label className="modal-field"><span>{t('Title')}</span><input className="rule-input" value={r.title} maxLength={80} autoFocus={i===0} aria-invalid={!!check.of(`title${i}`)||undefined} onChange={e=>set(i,{title:e.target.value})}/><FieldError text={check.of(`title${i}`)}/></label>
      <label className="modal-field"><span>{t('What to do')}<em>{t('optional')}</em></span><textarea className="rule-input" rows={3} value={r.body} maxLength={500} onChange={e=>set(i,{body:e.target.value})}/></label>
      <label className="modal-field"><span>{t('Reason')}</span><textarea className="rule-input" rows={2} value={r.reason} maxLength={300} aria-invalid={!!check.of(`reason${i}`)||undefined} onChange={e=>set(i,{reason:e.target.value})}/><FieldError text={check.of(`reason${i}`)}/></label></fieldset>)}
  </FormModal>
}
