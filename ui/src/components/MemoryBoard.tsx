import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Button } from '@geist-ui/core'
import { api } from '../api'
import type { MemoryDetail as Detail, MemoryKind, MemoryList, ProjectMemory, RuleProject } from '../types'
import { useI18n } from '../i18n'
import { settingsPath } from '../nav'
import { KINDS, KIND_KEYS, isTodo, kept, matches, notice, visibleTo } from '../lib/memories'
import { morph, rearrange } from '../lib/motion'
import { newIn, suggestionsOf, tidyScopes } from '../lib/tidy'
import type { BoardState, MemoryTab } from '../hooks/useMemoryBoard'
import { Avatar } from './Avatar'
import { Empty } from './Empty'
import { MiniCode } from './MemoryCode'
import { MemoryDetail } from './MemoryDetail'
import { MemoryEditor } from './MemoryEditor'
import { MAP_MIN, MemoryMap } from './MemoryMap'
import { MemoryTidy } from './MemoryTidy'
import { OrganizeModal } from './OrganizeMemories'
import { Segmented } from './Segmented'

const VIEW_KEY='bce-memory-view'
// From this many new memories on, having them organized is worth a hint.
const HINT=20
type View='cards'|'map'

// MemoryBoard shows memories as cards or tied to the code they are about. With
// project, they are those of one project. onRules is called when a memory became
// a rule.
export function MemoryBoard({list,memories,project,teamID,query='',board,onChanged,onRules,onNavigate}:{list:MemoryList;memories:ProjectMemory[];project?:RuleProject;teamID?:string;query?:string;board:BoardState;onChanged:()=>void;onRules:()=>void;onNavigate:(path:string)=>void}){
  const {t}=useI18n()
  const {shown,setShown,creating,setCreating}=board
  const [kind,setKind]=useState<MemoryKind|''>('')
  const [view,setView]=useState<View>(()=>localStorage.getItem(VIEW_KEY)==='map'?'map':'cards')
  const [width,setWidth]=useState(0)
  const [detail,setDetail]=useState<Detail|null>(null)
  const [editing,setEditing]=useState<ProjectMemory|null>(null)
  const [error,setError]=useState('')
  const [fresh,setFresh]=useState(true)
  const root=useRef<HTMLDivElement>(null),opened=useRef(0)
  // Lengths follow the font size, which grows with the window.
  useLayoutEffect(()=>{
    const el=root.current;if(!el)return
    const measure=()=>setWidth(Math.round(el.clientWidth*16/parseFloat(getComputedStyle(document.documentElement).fontSize)))
    measure()
    const watch=new ResizeObserver(measure);watch.observe(el)
    return()=>watch.disconnect()
  },[])
  useEffect(()=>()=>{opened.current++},[])

  const groups=useMemo(()=>({all:kept(memories),todo:memories.filter(isTodo),archived:memories.filter(m=>m.status==='archived')}),[memories])
  const visible=useMemo(()=>shown==='tidy'?[]:groups[shown].filter(m=>(!kind||m.kind===kind)&&matches(m,query)),[groups,shown,kind,query])
  const wide=width>=MAP_MIN,asMap=wide&&view==='map'
  const item=(id:string)=>root.current?.querySelector<HTMLElement>(`[data-item="${id}"]`)
  const panel=()=>root.current?.querySelector<HTMLElement>('.memory-detail')
  const close=useCallback(()=>{
    const id=detail?.memory.id;opened.current++
    if(!id)return
    morph(panel(),()=>setDetail(null),()=>item(id))
    item(id)?.focus({preventScroll:true})
  },[detail])
  const load=async(id:string)=>{
    const turn=++opened.current
    try{
      const next=await api<Detail>(`/api/v1/memories/${id}`)
      if(turn!==opened.current)return
      setError('')
      if(detail)setDetail(next)
      else morph(item(id),()=>setDetail(next),panel)
    }catch(e){if(turn===opened.current){setDetail(null);setError((e as Error).message)}}
  }
  const toggle=(id:string)=>detail?.memory.id===id?close():void load(id)
  const changed=()=>{onChanged();if(detail)void load(detail.memory.id)}
  const arrange=(change:()=>void)=>{setFresh(false);if(detail)change();else rearrange(root.current,change)}
  const choose=(next:MemoryTab)=>{setFresh(false);setShown(next);setDetail(null)}
  const {available,left}=list.organize,scopes=tidyScopes(list,memories),suggested=suggestionsOf(list,memories).length
  const unseen=shown==='all'&&available&&left>0&&scopes.find(s=>s.last?.status!=='running'&&newIn(s)>=HINT)
  return <div className="rules-board memory-board" ref={root}>
    {list.off&&<div className="idle-bar"><i className="status-dot"/><p><strong>{t('Project memories are off for you.')}</strong> {t('Your agents neither save nor get any.')}</p><div><Button auto scale={.7} onClick={()=>onNavigate(settingsPath('profile'))}>{t('Open settings')}</Button></div></div>}
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    {!memories.length?<Empty title={t('No memories yet.')} text={t('Agents save what the code does not tell: decisions, conventions and pitfalls. The next task that needs them gets them.')}/>:<>
      <div className="rule-bar">
        <Segmented large label={t('Status')} value={shown} options={[['all',`${t('All')} ${groups.all.length}`],['todo',`${t('To check')} ${groups.todo.length}`],...available||suggested||shown==='tidy'?[['tidy',`${t('Suggestions')} ${suggested}`]] as const:[],['archived',`${t('Archived')} ${groups.archived.length}`]]} onChange={choose}/>
        {shown!=='tidy'&&<div className="memory-tools">
          <div className="rule-scopes memory-kinds" role="group" aria-label={t('Kind')}>{KIND_KEYS.map(key=><button key={key} type="button" className={`k-${key}`} aria-pressed={kind===key} title={t(KINDS[key][1])} onClick={()=>arrange(()=>setKind(kind===key?'':key))}>{t(KINDS[key][0])}</button>)}</div>
          {wide&&<Segmented large label={t('View')} value={view} options={[['cards',t('Cards')],['map',t('By code')]]} onChange={v=>{localStorage.setItem(VIEW_KEY,v);arrange(()=>setView(v))}}/>}
        </div>}
      </div>
      {unseen&&<div className="idle-bar"><p>{t('{n} new memories about {project} have not been organized.',{n:newIn(unseen),project:unseen.project.label})}</p><div><Button auto scale={.7} onClick={()=>board.setOrganizing(true)}>{t('AI organizing')}</Button></div></div>}
      {shown==='tidy'?<MemoryTidy list={list} memories={memories} project={!!project} onOrganize={()=>board.setOrganizing(true)} onOpen={toggle} onChanged={onChanged} onRules={onRules}/>
      :!visible.length?<Empty title={t(query||kind?'No memories match.':shown==='todo'?'Nothing to check.':shown==='archived'?'Nothing is archived.':'No memories in use.')} text={t(query||kind?'Try a different keyword or kind.':shown==='todo'?'Memories to confirm, and those whose code has changed, show up here.':'Archived memories are not given to agents.')}/>
      :asMap?<MemoryMap memories={visible} width={width} project={!!project} opened={detail?.memory.id} onOpen={toggle}/>
      :<div className={`memory-cards${fresh?' fresh':''}`}>{visible.map(m=><MemoryCard key={m.id} memory={m} project={!!project} list={list} open={detail?.memory.id===m.id} onOpen={()=>toggle(m.id)}/>)}</div>}
    </>}
    {detail&&<MemoryDetail key={detail.memory.id} detail={detail} list={list} project={!!project} onClose={close} onEdit={()=>setEditing(detail.memory)} onChanged={changed} onGone={()=>{opened.current++;setDetail(null);onChanged()}}/>}
    {(creating||editing)&&<MemoryEditor list={list} memory={editing||undefined} project={project} teamID={teamID} onClose={()=>{setEditing(null);setCreating(false)}} onSaved={()=>{
      setEditing(null);setCreating(false)
      if(editing)changed();else{setShown('all');onChanged()}
    }}/>}
    {board.organizing&&<OrganizeModal list={list} memories={memories} onClose={()=>board.setOrganizing(false)} onStarted={review=>{setDetail(null);board.started(review)}}/>}
  </div>
}

function MemoryCard({memory:m,project,list,open,onOpen}:{memory:ProjectMemory;project:boolean;list:MemoryList;open:boolean;onOpen:()=>void}){
  const {t}=useI18n()
  const at=m.check?.anchors?.[0],up=notice(m)
  return <button type="button" data-item={m.id} className={`memory-card k-${m.kind}${open?' open':''}`} aria-expanded={open} onClick={onOpen}>
    {at?.code?.length?<MiniCode at={at}/>:<span className="memory-quote">{m.reason}</span>}
    <b>{m.title}</b>{m.body&&<span className="memory-do">{m.body}</span>}
    <span className="memory-meta"><Avatar user={{username:m.author||'?',avatar_url:m.avatar}}/><em>{t(KINDS[m.kind][0])}</em>
      <span className="memory-of">{[!project&&m.project,list.teams.length>0&&!m.team_id&&visibleTo(m,list,t)].filter(Boolean).join(' · ')}</span>
      <span className={`rule-uses${up?.todo?' warn':''}`}>{m.status==='archived'?t('Archived'):up?t(up.text):m.uses?t('Given {n} times',{n:m.uses.toLocaleString('en')}):t('Never given')}</span></span>
  </button>
}
