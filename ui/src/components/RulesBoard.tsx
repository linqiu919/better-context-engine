import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { BookOpen, Plus, X } from '../icons'
import { api, jsonBody } from '../api'
import type { DevRule, RuleDetail as Detail, RuleList, RuleMatch, RuleProject, RuleStatus, RuleTrigger } from '../types'
import { toast } from './Toasts'
import { useI18n } from '../i18n'
import { morph, prefersReducedMotion } from '../lib/motion'
import { TRIGGERS, TRIGGER_KEYS, activeCount, crowded, exampleFile, overlap, ruleHas, scopeKey, scopeName, textLines } from '../lib/rules'
import { Empty } from './Empty'
import { MustMark, RuleDetail, idle } from './RuleDetail'
import { RuleEditor } from './RuleFields'
import { Segmented } from './Segmented'
import { Select } from './Select'

// A column shows this many rules, and as many more each time one asks for them.
const LANE=15
const STATUS:[RuleStatus,string][]=[['active','In force'],['draft','Drafts'],['disabled','Turned off']]
type Stream={trigger:RuleTrigger;d:string}

// RulesBoard sorts rules by when they are given and shows, for a task somebody
// types, which ones an agent would get. With project, rules are the ones that
// apply to it. creating opens the form for a new rule.
export function RulesBoard({list,rules,project,teamID,query='',creating,onCreating,onChanged}:{list:RuleList;rules:DevRule[];project?:RuleProject;teamID?:string;query?:string;creating:boolean;onCreating:(on:boolean)=>void;onChanged:()=>void}){
  const {t}=useI18n()
  const [status,setStatus]=useState<RuleStatus>('active')
  const [scope,setScope]=useState('')
  const [text,setText]=useState('')
  const [files,setFiles]=useState<string[]>([])
  const [adding,setAdding]=useState(false)
  const [matches,setMatches]=useState<RuleMatch[]>([])
  const [error,setError]=useState('')
  const [detail,setDetail]=useState<Detail|null>(null)
  const [editing,setEditing]=useState<DevRule|null>(null)
  const [streams,setStreams]=useState<Stream[]>([])
  const [width,setWidth]=useState(0)
  const [lanes,setLanes]=useState<Partial<Record<RuleTrigger,number>>>({})
  const root=useRef<HTMLDivElement>(null),input=useRef<HTMLInputElement>(null),mirror=useRef<HTMLDivElement>(null)
  const typing=useRef(0),asked=useRef(0),opened=useRef(0),tops=useRef(new Map<string,number>())

  const scopes=useMemo(()=>{
    const all=new Map(rules.map(r=>[scopeKey(r),scopeName(r,list,t,project)])),order=['org','team','project','user']
    return [...all].sort((a,b)=>order.indexOf(a[0].split(':')[0])-order.indexOf(b[0].split(':')[0]))
  },[rules,list,project,t])
  const chosen=scopes.some(([key])=>key===scope)?scope:''
  const shown=useMemo(()=>rules.filter(r=>r.status===status&&(!chosen||scopeKey(r)===chosen)),[rules,status,chosen])
  // The search narrows what is shown, not what a task brings along.
  const found=useMemo(()=>shown.filter(r=>ruleHas(r,query)),[shown,query]),over=useMemo(()=>crowded(list,rules,project),[list,rules,project])
  const live=status==='active'&&!!(text.trim()||files.length)

  // The answer for the previous words stays until the next one is there.
  const state=rules.map(r=>`${r.id}${r.version}${r.status}`).join()
  useEffect(()=>{
    const id=++asked.current
    if(!live){setMatches([]);setError('');return}
    const timer=window.setTimeout(()=>{
      api<{matches:RuleMatch[]}>('/api/v1/rules/try',{method:'POST',...jsonBody({task:text,files,project:project?.id})}).then(
        r=>{if(id===asked.current){setMatches(r.matches);setError('')}},
        e=>{if(id===asked.current)setError((e as Error).message)})
    },300)
    return()=>window.clearTimeout(timer)
  },[live,text,files,project?.id,state])
  useEffect(()=>()=>{window.clearInterval(typing.current);asked.current++;opened.current++},[])

  // Rules given with every task are known before the server answers.
  const hits=useMemo(()=>{
    const out=new Map<string,RuleMatch>()
    if(!live)return out
    const found=new Map(matches.map(m=>[m.id,m]))
    for(const r of shown){const m=found.get(r.id)||(r.trigger==='always'?{id:r.id,reason:r.trigger,full:true}:undefined);if(m)out.set(r.id,m)}
    return out
  },[live,matches,shown])
  const tokens=shown.reduce((n,r)=>n+(hits.get(r.id)?.full?r.tokens:0),0)

  // The words a description matched by, or all of the text when none is shared.
  const spans=useMemo(()=>{
    const found:[number,number][]=[]
    for(const m of hits.values())if(m.reason==='topic'&&text.trim()){
      const at=overlap(text,m.detail||'')||[text.search(/\S/),text.trimEnd().length] as [number,number]
      if(!found.some(([a,b])=>at[0]<b&&at[1]>a))found.push(at)
    }
    return found.sort((a,b)=>a[0]-b[0])
  },[hits,text])

  useEffect(()=>{
    const el=root.current;if(!el)return
    const watch=new ResizeObserver(()=>setWidth(el.clientWidth))
    watch.observe(el)
    return()=>watch.disconnect()
  },[])
  // Streams lead from the matching words and files to their column. Cards that
  // changed places slide there.
  useLayoutEffect(()=>{
    const el=root.current;if(!el)return
    const svg=el.querySelector('.rule-flow svg'),next:Stream[]=[]
    if(live&&svg){
      const box=svg.getBoundingClientRect(),h=box.height
      const from:Partial<Record<RuleTrigger,[number,number,number][]>>={}
      const at=(node:Element,floor=0):[number,number,number]=>{const r=node.getBoundingClientRect();return [r.left-box.left,r.right-box.left,Math.min(floor,r.bottom-box.top)]}
      if([...hits.values()].some(m=>m.reason==='always'))from.always=[[14,34,0]]
      const view=mirror.current?at(mirror.current):[0,0,0]
      const words=[...el.querySelectorAll('.rule-mirror mark')].map(m=>at(m)).map(([a,b,y])=>[Math.max(a,view[0]),Math.min(b,view[1]),y] as [number,number,number]).filter(([a,b])=>b>a)
      if(words.length)from.topic=words
      const chips=[...el.querySelectorAll('.rule-chip.hit')].map(m=>at(m))
      if(chips.length)from.files=chips
      for(const trigger of TRIGGER_KEYS){
        const lane=el.querySelector(`.rule-lane.t-${trigger}`),parts=from[trigger]
        if(!lane||!parts)continue
        const [a,z]=at(lane),w=(z-a)/parts.length
        parts.forEach(([p,q,y],i)=>{const l=a+w*i,r=l+w;next.push({trigger,d:`M${p} ${y}C${p} ${h*.56} ${l} ${h*.42} ${l} ${h}L${r} ${h}C${r} ${h*.42} ${q} ${h*.56} ${q} ${y}Z`})})
      }
    }
    setStreams(cur=>JSON.stringify(cur)===JSON.stringify(next)?cur:next)
    const now=new Map<string,number>()
    el.querySelectorAll<HTMLElement>('.rule-card').forEach(card=>{
      const id=card.dataset.rule!,top=card.offsetTop,before=tops.current.get(id)
      now.set(id,top)
      if(before!==undefined&&Math.abs(before-top)>2&&!prefersReducedMotion())card.animate([{transform:`translateY(${before-top}px)`},{transform:'none'}],{duration:380,easing:'cubic-bezier(.3,.8,.2,1)'})
    })
    tops.current=now
  },[hits,found,lanes,live,spans,files,adding,width,status])

  const stopTyping=()=>window.clearInterval(typing.current)
  const topic=shown.find(r=>r.trigger==='topic'&&r.topics?.length)?.topics![0]||'',pattern=shown.find(r=>r.trigger==='files'&&r.paths?.length)?.paths![0]||''
  const example=()=>{
    const file=pattern?[exampleFile(pattern)]:[]
    if(prefersReducedMotion()||!topic){setText(topic);setFiles(file);return}
    let n=0
    typing.current=window.setInterval(()=>{setText(topic.slice(0,++n));if(n>=topic.length){stopTyping();setFiles(file)}},45)
  }
  const clear=()=>{stopTyping();setText('');setFiles([]);input.current?.focus()}
  const addFiles=(value:string)=>{setAdding(false);setFiles(cur=>[...new Set([...cur,...value.split(/[\s,，]+/).filter(Boolean)])].slice(0,20))}

  // The card grows into the panel and back where the browser can do that.
  const card=(id:string)=>root.current?.querySelector<HTMLElement>(`.rule-card[data-rule="${id}"]`)
  const panel=()=>root.current?.querySelector<HTMLElement>('.rule-detail')
  const close=useCallback(()=>{
    const id=detail?.rule.id;opened.current++
    if(id)morph(panel(),()=>setDetail(null),()=>card(id))
    if(id)card(id)?.focus({preventScroll:true})
  // eslint-disable-next-line react-hooks/exhaustive-deps
  },[detail])
  const load=async(id:string)=>{
    const turn=++opened.current
    try{
      const next=await api<Detail>(`/api/v1/rules/${id}`)
      if(turn!==opened.current)return
      if(detail)setDetail(next)
      else morph(card(id),()=>setDetail(next),panel)
    }catch(e){if(turn===opened.current)toast.error(e)}
  }
  const changed=()=>{onChanged();if(detail)void load(detail.rule.id)}

  const count=(s:RuleStatus)=>s==='active'?activeCount(rules):rules.filter(r=>r.status===s).length
  return <div className="rules-board" ref={root}>
    <div className="rule-bar">
      <Segmented large label={t('Status')} value={status} options={STATUS.map(([key,label])=>[key,`${t(label)} ${count(key)}`] as const)} onChange={v=>{setStatus(v);setDetail(null)}}/>
      {scopes.length>1&&(scopes.length<=5?<div className="rule-scopes" role="group" aria-label={t('For whom')}>{scopes.map(([key,label])=><button key={key} type="button" aria-pressed={chosen===key} onClick={()=>setScope(chosen===key?'':key)}>{label}</button>)}</div>
        :<Select label={t('For whom')} value={chosen} options={[['',t('For everybody')],...scopes]} onChange={setScope}/>)}
    </div>
    {status==='active'&&activeCount(rules)>0&&<>
      <div className="rule-try">
        <div className="rule-task">
          <div className="rule-mirror" aria-hidden="true" ref={mirror}>{marked(text,spans)}</div>
          <input ref={input} value={text} spellCheck={false} maxLength={2000} aria-label={t('Try it: describe a task')} placeholder={t('Describe a task to see which rules come along')}
            onChange={e=>{stopTyping();setText(e.target.value)}} onScroll={e=>{if(mirror.current)mirror.current.scrollLeft=e.currentTarget.scrollLeft}}/>
        </div>
        {files.map(f=><button key={f} type="button" className={`rule-chip t-files${[...hits.values()].some(m=>m.reason==='files'&&m.detail===f)?' hit':''}`} title={`${f} · ${t('Remove')}`} onClick={()=>setFiles(cur=>cur.filter(v=>v!==f))}><span>{f}</span><X size={11}/></button>)}
        {adding?<input className="rule-file" autoFocus spellCheck={false} aria-label={t('File path')} placeholder="src/api/refund.ts" onBlur={e=>addFiles(e.target.value)} onKeyDown={e=>{if(e.key==='Enter')addFiles(e.currentTarget.value);if(e.key==='Escape'){e.currentTarget.value='';setAdding(false)}}}/>
          :<button type="button" className="rule-add" onClick={()=>setAdding(true)}><Plus size={13}/>{t('File')}</button>}
        {live?<button type="button" className="rule-add" onClick={clear}>{t('Clear')}</button>:(topic||pattern)&&<button type="button" className="rule-add" onClick={example}>{t('Try an example')}</button>}
      </div>
      <div className={`rule-flow${live?' open':''}`}><svg aria-hidden="true">{streams.map((s,i)=><path key={`${s.trigger}${streams.slice(0,i).filter(v=>v.trigger===s.trigger).length}`} className={`t-${s.trigger}`} d={s.d}/>)}</svg>
        {live&&<p role="status"><b>{t('{n} rules come along',{n:hits.size})}</b>{t('about {n} tokens',{n:tokens.toLocaleString('en')})}</p>}</div>
    </>}
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    {status==='active'&&over&&<div className="idle-bar"><i className="status-dot warn"/><p><strong>{t('The rules {project} gets with every task take about {n} tokens; {max} fit.',{project:over.project,n:over.tokens.toLocaleString('en'),max:list.always_limit})}</strong> {t('Of the others agents only get the title. Give them by topic or by file instead.')}</p></div>}
    {shown.length>0&&!found.length?<Empty icon={BookOpen} title={t('No rules match.')} text={t('Try a different keyword.')}/>
    :!shown.length?<Empty icon={BookOpen} title={t(status==='draft'?'No drafts.':status==='disabled'?'Nothing is turned off.':'No rules in force.')} text={t(status==='active'?'Write one, or import the guidelines you already have.':'Rules you set aside are kept here.')}/>
    :<div className={`rule-lanes${live?' testing':''}`}>{TRIGGER_KEYS.map(trigger=>{
      const all=found.filter(r=>r.trigger===trigger),lit=all.filter(r=>hits.has(r.id)),rest=all.filter(r=>!hits.has(r.id)),room=lanes[trigger]||LANE,left=rest.length-room
      const draw=(r:DevRule)=><RuleCard key={r.id} rule={r} match={hits.get(r.id)} scope={scopeName(r,list,t,project)} open={detail?.rule.id===r.id} onOpen={()=>detail?.rule.id===r.id?close():void load(r.id)}/>
      return <section key={trigger} className={`rule-lane t-${trigger}${lit.length?' lit':''}`} aria-label={t(TRIGGERS[trigger][0])}>
        <div className="rule-lane-top"><h2>{t(TRIGGERS[trigger][0])}<small>{t(TRIGGERS[trigger][1])}</small>{all.length>0&&<i>{all.length}</i>}</h2>{lit.map(draw)}</div>
        <div className="rule-lane-rest">{rest.slice(0,room).map(draw)}{left>0&&<button type="button" className="text-link" onClick={()=>setLanes(cur=>({...cur,[trigger]:room+LANE}))}>{t('Show {n} more',{n:Math.min(left,LANE)})}</button>}</div>
      </section>
    })}</div>}
    {detail&&<RuleDetail key={detail.rule.id} detail={detail} list={list} project={project} onClose={close} onEdit={()=>setEditing(detail.rule)} onChanged={changed} onDeleted={()=>{setDetail(null);onChanged()}}/>}
    {(creating||editing)&&<RuleEditor list={list} rule={editing||undefined} project={project} teamID={teamID} onClose={()=>{setEditing(null);onCreating(false)}} onSaved={saved=>{
      setEditing(null);onCreating(false);setStatus(saved.status)
      if(editing)changed();else onChanged()
    }}/>}
  </div>
}

function marked(text:string,spans:[number,number][]){
  let at=0
  return <>{spans.map(([a,b])=>{const plain=text.slice(at,a);at=b;return <span key={a}>{plain}<mark className="t-topic">{text.slice(a,b)}</mark></span>})}{text.slice(at)}</>
}

function RuleCard({rule,match,scope,open,onOpen}:{rule:DevRule;match?:RuleMatch;scope:string;open:boolean;onOpen:()=>void}){
  const {t,language}=useI18n()
  const quote=(v:string)=>language==='zh'?`“${v}”`:`"${v}"`
  const unused=idle(rule)
  return <button type="button" data-rule={rule.id} className={`rule-card${match?' hit':''}${open?' open':''}`} aria-expanded={open} onClick={onOpen}>
    <b>{rule.title}</b>
    <span className={`rule-peek ${rule.trigger}`}>{rule.trigger==='topic'?rule.topics?.slice(0,3).map(v=><span key={v} className={match?.detail===v?'on':undefined}>{quote(v)}</span>)
      :rule.trigger==='files'?rule.paths?.slice(0,3).map(v=><span key={v}>{v}</span>)
      :textLines(rule,rule.trigger==='manual'?3:2).map((v,i)=><span key={i}>{v}</span>)}</span>
    <span className="rule-meta"><MustMark must={rule.must}/><span className="rule-scope">{scope}</span>
      <span className={`rule-uses${unused?' warn':''}`}>{match&&!match.full?t('title only'):rule.status==='draft'?t('Not published'):rule.status==='disabled'?t('Turned off'):unused?t('Never given'):t('{n} times',{n:rule.uses.toLocaleString('en')})}</span></span>
  </button>
}
