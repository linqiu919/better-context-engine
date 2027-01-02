import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Brain } from '../icons'
import { Button } from './Button'
import { api, jsonBody } from '../api'
import type { MemoryDetail as Detail, MemoryKind, MemoryList, ProjectMemory, RuleProject } from '../types'
import { toast } from './Toasts'
import { useI18n } from '../i18n'
import { settingsPath } from '../nav'
import { KINDS, KIND_KEYS, isPending, isTodo, kept, matches, notice, placeText, visibleTo } from '../lib/memories'
import { morph, rearrange } from '../lib/motion'
import { newIn, suggestionsOf, tidyScopes } from '../lib/tidy'
import type { BoardState, MemoryTab } from '../hooks/useMemoryBoard'
import { usePaged } from '../hooks/usePaged'
import { Avatar } from './Avatar'
import { Empty } from './Empty'
import { MiniCode } from './MemoryCode'
import { MemoryDetail } from './MemoryDetail'
import { MemoryEditor } from './MemoryEditor'
import { MAP_MIN, MemoryMap } from './MemoryMap'
import { MemoryTidy } from './MemoryTidy'
import { OrganizeModal } from './OrganizeMemories'
import { Pagination } from './Pagination'
import { Segmented } from './Segmented'
import { Select } from './Select'

const VIEW_KEY='bce-memory-view'
// From this many new memories on, having them organized is worth a hint.
const HINT=20
const VIEWS=[['list','List'],['cards','Cards'],['map','By code']] as const
type View=typeof VIEWS[number][0]
const SIZE=20
// From this share of the limit on a project is called nearly full.
const NEARLY=.9
const ORDERS=[['new','Newest first'],['uses','Most given'],['old','Longest unconfirmed']] as const
type Order=typeof ORDERS[number][0]
const first=(m:ProjectMemory)=>m.anchors?.[0]?.path||'\uffff'
const sorted=(list:ProjectMemory[],by:Order|'file')=>by==='new'?list:[...list].sort((a,b)=>by==='uses'?b.uses-a.uses:by==='old'?a.confirmed_at.localeCompare(b.confirmed_at):a.project.localeCompare(b.project)||first(a).localeCompare(first(b)))

// MemoryBoard shows memories in words, as cards or tied to the code they are
// about, a page at a time. With project, they are those of one project. onRules is called when a memory became
// a rule.
export function MemoryBoard({list,memories,project,teamID,board,onChanged,onRules,onNavigate}:{list:MemoryList;memories:ProjectMemory[];project?:RuleProject;teamID?:string;board:BoardState;onChanged:()=>void;onRules:()=>void;onNavigate:(path:string)=>void}){
  const {t}=useI18n()
  const {shown,setShown,query,creating,setCreating}=board
  const [kind,setKind]=useState<MemoryKind|''>('')
  const [view,setView]=useState<View>(()=>VIEWS.find(([v])=>v===localStorage.getItem(VIEW_KEY))?.[0]||'list')
  const [about,setAbout]=useState(''),[order,setOrder]=useState<Order>('new')
  const [width,setWidth]=useState(0)
  const [detail,setDetail]=useState<Detail|null>(null)
  const [editing,setEditing]=useState<ProjectMemory|null>(null)
  const [fresh,setFresh]=useState(true)
  // What to do with several memories that wait to be confirmed at once.
  const [picked,setPicked]=useState<string[]|null>(null)
  const [busy,setBusy]=useState('')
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
  const projects=useMemo(()=>project?[]:[...new Map(memories.map(m=>[m.project_id||m.project_key,m.project]))].sort((a,b)=>a[1].localeCompare(b[1])),[memories,project])
  const only=projects.some(([id])=>id===about)?about:''
  const wide=width>=MAP_MIN,views=VIEWS.filter(([v])=>wide||v!=='map'),as=view==='map'&&(!wide||picked)?'list':view
  // By code, what is about the same file stands on the same page.
  const by=as==='map'?'file':order
  const visible=useMemo(()=>shown==='tidy'?[]:sorted(groups[shown].filter(m=>(!kind||m.kind===kind)&&(!only||(m.project_id||m.project_key)===only)&&matches(m,query)),by),[groups,shown,kind,only,query,by])
  const waiting=useMemo(()=>shown==='todo'?visible.filter(isPending):[],[shown,visible]),cards=picked?waiting:visible,chosen=waiting.filter(m=>picked?.includes(m.id))
  const {page,setPage,paged,total}=usePaged(cards,SIZE)
  useEffect(()=>setPage(1),[shown,kind,only,query,by,setPage])
  const turn=(n:number)=>{setFresh(false);setPage(n);root.current?.closest('.main')?.scrollTo({top:0})}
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
        if(detail)setDetail(next)
      else morph(item(id),()=>setDetail(next),panel)
    }catch(e){if(turn===opened.current){setDetail(null);toast.error(e)}}
  }
  const toggle=(id:string)=>detail?.memory.id===id?close():void load(id)
  const changed=()=>{onChanged();if(detail)void load(detail.memory.id)}
  const arrange=(change:()=>void)=>{setFresh(false);if(detail)change();else rearrange(root.current,change)}
  const choose=(next:MemoryTab)=>{setFresh(false);setShown(next);setDetail(null);setPicked(null)}
  const pick=(id:string)=>setPicked(cur=>cur&&(cur.includes(id)?cur.filter(v=>v!==id):[...cur,id]))
  const settle=async(status:'active'|'archived')=>{
    setBusy(status)
    try{
      for(let i=0;i<chosen.length;i+=5)await Promise.all(chosen.slice(i,i+5).map(m=>api(`/api/v1/memories/${m.id}/status`,{method:'POST',...jsonBody({status,version:m.version})})))
      setPicked(null)
    }catch(e){toast.error(e)}finally{setBusy('');onChanged()}
  }
  const {available,left}=list.organize,scopes=tidyScopes(list,memories),suggested=suggestionsOf(list,memories).length
  const unseen=shown==='all'&&available&&left>0&&scopes.find(s=>s.last?.status!=='running'&&newIn(s)>=HINT)
  const full=shown==='all'&&scopes.find(s=>s.memories.length>=list.limit*NEARLY)
  return <div className="rules-board memory-board" ref={root}>
    {list.off&&<div className="idle-bar"><i className="status-dot"/><p><strong>{t('Project memories are off for you.')}</strong> {t('Your agents neither save nor get any.')}</p><div><Button auto scale={.7} onClick={()=>onNavigate(settingsPath('profile'))}>{t('Open settings')}</Button></div></div>}
    {!memories.length?<Empty icon={Brain} title={t('No memories yet.')} text={t('Agents save what the code does not tell: decisions, conventions and pitfalls. The next task that needs them gets them.')}/>:<>
      <div className="rule-bar">
        <Segmented large label={t('Status')} value={shown} options={[['all',`${t('All')} ${groups.all.length}`],['todo',`${t('To check')} ${groups.todo.length}`],...available||suggested||shown==='tidy'?[['tidy',`${t('Suggestions')} ${suggested}`]] as const:[],['archived',`${t('Archived')} ${groups.archived.length}`]]} onChange={choose}/>
        {shown!=='tidy'&&<div className="memory-tools">
          <div className="rule-scopes memory-kinds" role="group" aria-label={t('Kind')}>{KIND_KEYS.map(key=><button key={key} type="button" className={`k-${key}`} aria-pressed={kind===key} title={t(KINDS[key][1])} onClick={()=>arrange(()=>setKind(kind===key?'':key))}>{t(KINDS[key][0])}</button>)}</div>
          {projects.length>1&&<Select label={t('Project')} value={only} options={[['',t('All projects')],...projects]} onChange={id=>arrange(()=>setAbout(id))}/>}
          {memories.length>SIZE&&<Select label={t('Order')} title={as==='map'?t('Ordered by file'):undefined} disabled={as==='map'} value={order} options={ORDERS.map(([v,label])=>[v,t(label)])} onChange={next=>arrange(()=>setOrder(next))}/>}
          <Segmented large label={t('View')} value={as} options={views.map(([v,label])=>[v,t(label)] as const)} onChange={v=>{localStorage.setItem(VIEW_KEY,v);arrange(()=>setView(v))}}/>
        </div>}
      </div>
      {full?<div className="idle-bar"><i className="status-dot warn"/><p><strong>{t('{project} has {n} of at most {max} memories.',{project:full.project.label,n:full.memories.length,max:list.limit})}</strong> {t(full.team?'Archive or merge some, or nobody can share more.':'When it is full, those nobody confirmed and no agent got for 30 days are archived for new ones.')}</p>{available&&left>0&&<div><Button auto scale={.7} onClick={()=>board.setOrganizing(true)}>{t('AI organizing')}</Button></div>}</div>
      :unseen&&<div className="idle-bar"><p>{t('{n} new memories about {project} have not been organized.',{n:newIn(unseen),project:unseen.project.label})}</p><div><Button auto scale={.7} onClick={()=>board.setOrganizing(true)}>{t('AI organizing')}</Button></div></div>}
      {waiting.length>1&&<div className="idle-bar" role={picked?'group':undefined} aria-label={picked?t('Pick several'):undefined}>{picked
        ?<><p>{t('{n} of {m} picked',{n:chosen.length,m:waiting.length})}</p><div><button type="button" className="text-link" onClick={()=>setPicked(chosen.length===waiting.length?[]:waiting.map(m=>m.id))}>{t(chosen.length===waiting.length?'Pick none':'Pick all')}</button>
          <Button auto scale={.7} type="secondary" loading={busy==='active'} disabled={!chosen.length||!!busy} onClick={()=>void settle('active')}>{t('Confirm')}</Button><Button auto scale={.7} loading={busy==='archived'} disabled={!chosen.length||!!busy} onClick={()=>void settle('archived')}>{t('Archive')}</Button>
          <button type="button" className="text-link" disabled={!!busy} onClick={()=>setPicked(null)}>{t('Cancel')}</button></div></>
        :<><p>{t('{n} memories wait for you. Agents only get those you confirm.',{n:waiting.length})}</p><div><Button auto scale={.7} onClick={()=>{setFresh(false);setDetail(null);setPicked([])}}>{t('Pick several')}</Button></div></>}</div>}
      {shown==='tidy'?<MemoryTidy list={list} memories={memories} project={!!project} onOrganize={()=>board.setOrganizing(true)} onOpen={toggle} onChanged={onChanged} onRules={onRules}/>
      :!visible.length?<Empty icon={Brain} title={t(query||kind||only?'No memories match.':shown==='todo'?'Nothing to check.':shown==='archived'?'Nothing is archived.':'No memories in use.')} text={t(query||kind||only?'Try a different keyword or kind.':shown==='todo'?'Memories to confirm, and those of the team whose code has changed, show up here.':'Archived memories are not given to agents.')}/>
      :as==='map'?<MemoryMap memories={paged} width={width} project={!!project} opened={detail?.memory.id} onOpen={toggle}/>
      :as==='list'?<div className="memory-rows">{paged.map(m=><MemoryRow key={m.id} memory={m} project={!!project} list={list} open={detail?.memory.id===m.id} picked={picked?.includes(m.id)} onOpen={()=>picked?pick(m.id):toggle(m.id)}/>)}</div>
      :<div className={`memory-cards${fresh?' fresh':''}`}>{paged.map(m=><MemoryCard key={m.id} memory={m} project={!!project} list={list} open={detail?.memory.id===m.id} picked={picked?.includes(m.id)} onOpen={()=>picked?pick(m.id):toggle(m.id)}/>)}</div>}
      {shown!=='tidy'&&<Pagination total={total} page={page} size={SIZE} onChange={turn}/>}
    </>}
    {detail&&<MemoryDetail key={detail.memory.id} detail={detail} list={list} project={!!project} onClose={close} onEdit={()=>setEditing(detail.memory)} onChanged={changed} onGone={()=>{opened.current++;setDetail(null);onChanged()}}/>}
    {(creating||editing)&&<MemoryEditor list={list} memory={editing||undefined} project={project} teamID={teamID} onClose={()=>{setEditing(null);setCreating(false)}} onSaved={()=>{
      setEditing(null);setCreating(false)
      if(editing)changed();else{setShown('all');onChanged()}
    }}/>}
    {board.organizing&&<OrganizeModal list={list} memories={memories} onClose={()=>board.setOrganizing(false)} onChanged={onChanged} onStarted={review=>{setDetail(null);board.started(review)}}/>}
  </div>
}

// picked is set while several are being picked.
type ItemProps={memory:ProjectMemory;project:boolean;list:MemoryList;open:boolean;picked?:boolean;onOpen:()=>void}
const PLACES=3

// MemoryRow says all of a memory in words: what it holds, why, and where in the
// code it applies.
function MemoryRow({memory:m,project,list,open,picked,onOpen}:ItemProps){
  const {t}=useI18n()
  const up=notice(m),places=placeText(m).split('\n').filter(Boolean),archived=m.status==='archived'
  const state=archived?'Archived':up?up.text:m.check?'Same as the code':''
  return <button type="button" data-item={m.id} className={`memory-row k-${m.kind}${open||picked?' open':''}`} {...picked===undefined?{'aria-expanded':open}:{'aria-pressed':picked}} onClick={onOpen}>
    <em>{t(KINDS[m.kind][0])}</em>
    <span className="memory-say"><b>{m.title}</b>{m.body&&<span>{m.body}</span>}
      <span className="memory-because"><small>{t('Reason')}</small><span>{m.reason}</span>
        {places.length>0&&<><small>{t('Code it is about')}</small><span className="memory-at">{places.slice(0,PLACES).map(p=><code key={p}>{p}</code>)}{places.length>PLACES&&<i>+{places.length-PLACES}</i>}</span></>}</span></span>
    <span className="memory-side">{state&&<span className="state"><i className={`status-dot ${archived?'':up?up.todo?'warn':'':'ok'}`}/>{t(state)}</span>}
      <span>{m.uses?t('Given {n} times',{n:m.uses.toLocaleString('en')}):t('Never given')}</span>
      <span className="memory-who"><Avatar user={{username:m.author||'?',avatar_url:m.avatar}}/>{[m.author,!project&&m.project,list.teams.length>0&&!m.team_id&&visibleTo(m,list,t)].filter(Boolean).join(' · ')}</span></span>
  </button>
}

function MemoryCard({memory:m,project,list,open,picked,onOpen}:ItemProps){
  const {t}=useI18n()
  const at=m.check?.anchors?.[0],up=notice(m)
  return <button type="button" data-item={m.id} className={`memory-card k-${m.kind}${open||picked?' open':''}`} {...picked===undefined?{'aria-expanded':open}:{'aria-pressed':picked}} onClick={onOpen}>
    {at?.code?.length?<MiniCode at={at}/>:<span className="memory-quote">{m.reason}</span>}
    <b>{m.title}</b>{m.body&&<span className="memory-do">{m.body}</span>}
    <span className="memory-meta"><Avatar user={{username:m.author||'?',avatar_url:m.avatar}}/><em>{t(KINDS[m.kind][0])}</em>
      <span className="memory-of">{[!project&&m.project,list.teams.length>0&&!m.team_id&&visibleTo(m,list,t)].filter(Boolean).join(' · ')}</span>
      <span className={`rule-uses${up?.todo?' warn':''}`}>{m.status==='archived'?t('Archived'):up?t(up.text):m.uses?t('Given {n} times',{n:m.uses.toLocaleString('en')}):t('Never given')}</span></span>
  </button>
}
