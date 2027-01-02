import { PointerEvent, ReactNode, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ClaudeMark, CodexMark, CursorMark, VSCodeMark, ZedMark } from '../components/ToolMarks'
import { Check } from '../icons'
import { useI18n } from '../i18n'
import { prefersReducedMotion } from '../lib/motion'

const n=(i:number)=>({'--i':i}) as React.CSSProperties
type Line=[string,string,('hot'|'add'|'del')?]
const FOUND:Line[]=[
  ['42','func (s *Service) Refund(ctx context.Context, r Request) error {'],
  ['43','    order, err := s.orders.Get(ctx, r.OrderID)'],
  ['44','    if err != nil {'],
  ['45','        return err'],
  ['46','    }'],
  ['47','    return s.channel.Refund(ctx, order, r.Amount)','hot'],
  ['48','}'],
]
const Code=({of}:{of:Line[]})=><pre className="stage-code">{of.map(([no,text,kind],i)=><span key={i} className={kind} style={n(i)}><i>{no}</i>{text}</span>)}</pre>
const TOOLS=[[ClaudeMark,'Claude Code'],[CodexMark,'Codex'],[CursorMark,'Cursor'],[VSCodeMark,'VS Code'],[ZedMark,'Zed']] as const

// A scene is one headline, the card that lies in front with it (ALL lays the
// three side by side) and the tools that receive it. Headlines come in two
// parts, which stay whole when a narrow screen breaks the line. The Chinese ones
// use only characters that the display font holds.
const ALL=-1
type Scene={tab:string;zh:[string,string];en:[string,string];sub:string;card:number;to:number[]}
const SCENES:Scene[]=[
  {tab:'Complete the harness',zh:['Harness 工具的','最佳搭档'],en:['The best partner ','for your harness'],
    sub:'BCE keeps the rules, memories and code context of your team in one place, for every coding tool.',
    card:ALL,to:[0,1,2,3,4]},
  {tab:'Share the rules',zh:['让每个智能体','使用同一套规则'],en:['One set of rules ','for every agent'],
    sub:'Rules are kept in one place, and every coding tool reads the same ones.',
    card:1,to:[0,1,2,3,4]},
  {tab:'Keep the memories',zh:['更换智能体，','项目记忆依然保留'],en:['Change agents, ','keep the memories'],
    sub:'Memories belong to the project. They outlast a session and a change of tools.',
    card:2,to:[0]},
  {tab:'Know the project',zh:['让编码智能体','更了解你的项目'],en:['Coding agents that ','know your project'],
    sub:'Related code, team rules and project memories are at hand from the first step of every task.',
    card:0,to:[0]},
]

// The scene that puts a card in front.
const SCENE_OF=[3,1,2]
// shuffle moves the cards from where they were to where they now lie. In the deck
// one card travels: it is drawn out to a side while the others make way, changes
// its depth there and slides in again, as a card is moved by hand.
function shuffle(cards:HTMLElement[],from:string[],mover:number,leaves:boolean,dir:number){
  cards.forEach((el,i)=>{
    el.getAnimations().forEach(a=>{if(a.id==='shuffle')a.cancel()})
    const to=getComputedStyle(el).transform
    if(from[i]===to)return
    if(mover<0){el.animate([{transform:from[i]},{transform:to}],{id:'shuffle',duration:1150,easing:'cubic-bezier(.25, 1.18, .4, 1)'});return}
    const at=(x:number,z:number,turn:number,size:number)=>`translate3d(${-50+x*dir}%, 30px, ${z}px) rotate(${turn*dir}deg) scale(${size})`
    const out=leaves?1:-1,ease='cubic-bezier(.45, 0, .3, 1)'
    const way=i===mover
      ?[{transform:at(58,60*out,4,.86),offset:.45},{transform:at(58,-60*out,4,.86),offset:.52,easing:'cubic-bezier(.4, 0, .2, 1)'}]
      :[{transform:at(-37,el.classList.contains('deck-0')||el.classList.contains('deck-1')&&!leaves?10:0,-1.2,.97),offset:.48,easing:'cubic-bezier(.35, 0, .2, 1.12)'}]
    el.animate([{transform:from[i],easing:ease},...way,{transform:to}],{id:'shuffle',duration:1200})
  })
}

// HomeHero states what BCE is for: headlines that take turns, and the mark of
// BCE enlarged into three cards, which hold what it knows about a project. The
// bar of the current headline times the change, so that pausing it pauses all.
export function HomeHero({children}:{children:ReactNode}){
  const {t,language}=useI18n()
  const [at,setAt]=useState(0),[prev,setPrev]=useState(-1),[auto,setAuto]=useState(()=>!prefersReducedMotion()),[moved,setMoved]=useState(false)
  const stack=useRef<HTMLDivElement>(null),move=useRef<{from:string[];dir:number}|null>(null)
  const cardsOf=()=>Array.from(stack.current?.children||[]) as HTMLElement[]
  const show=(i:number,dir=-1)=>{
    if(i===at)return
    if(!prefersReducedMotion())move.current={from:cardsOf().map(el=>getComputedStyle(el).transform),dir}
    setPrev(at);setAt(i);setMoved(false)
  }
  useLayoutEffect(()=>{
    const m=move.current
    move.current=null
    if(!m||prev<0)return
    const was=SCENES[prev].card,is=SCENES[at].card,leaves=(is-was+3)%3===1
    shuffle(cardsOf(),m.from,was===ALL||is===ALL?-1:leaves?was:is,leaves,m.dir)
  },[at])
  // The scene about the memories changes the tool halfway through.
  useEffect(()=>{
    if(SCENES[at].card!==2)return
    const id=window.setTimeout(()=>setMoved(true),2600)
    return()=>window.clearTimeout(id)
  },[at])
  const scene=SCENES[at],to=scene.card===2&&moved?[1]:scene.to
  const state=(i:number)=>i===at?'on':i===prev?'off':undefined
  // A pointer that comes onto the deck moves the front card to the back, once;
  // the headlines wait until it has left. Where the cards lie at rest decides, as
  // they pass below the pointer while they move.
  const deck=useRef<HTMLDivElement>(null),[held,setHeld]=useState(false),enter=useRef(0),latest=useRef(show)
  latest.current=show
  useEffect(()=>()=>window.clearTimeout(enter.current),[])
  const hover=(on:boolean,dir=-1)=>{
    if(on===held)return
    setHeld(on);window.clearTimeout(enter.current)
    if(on&&scene.card!==ALL)enter.current=window.setTimeout(()=>latest.current(SCENE_OF[(scene.card+1)%3],dir),90)
  }
  // The front card, or any while the cards still move, makes room for the next.
  const pick=(i:number)=>{
    const moving=cardsOf().some(el=>el.getAnimations().some(a=>a.id==='shuffle'))
    setAuto(false);show(SCENE_OF[scene.card!==ALL&&(moving||scene.card===i)?(scene.card+1)%3:i])
  }
  // The deck leans a little towards the pointer.
  const lean=(e?:PointerEvent<HTMLDivElement>)=>{
    const el=deck.current
    if(!el||prefersReducedMotion()||(e&&e.pointerType!=='mouse'))return
    const r=el.getBoundingClientRect(),x=e?e.clientX-r.left-r.width/2:0
    const half=(cardsOf()[0]?.offsetWidth||0)*(scene.card===ALL?.82:.5)+20
    hover(!!e&&Math.abs(x)<half,x<0?1:-1)
    el.style.setProperty('--ry',e?`${((e.clientX-r.left)/r.width-.5)*6}deg`:'0deg')
    el.style.setProperty('--rx',e?`${(.5-(e.clientY-r.top)/r.height)*5}deg`:'0deg')
  }
  const cards=[
    ['Code','internal/refund/service.go',<Code of={FOUND}/>],
    ['Rules',t('3 rules'),<ul className="stage-rules">{[['Company','Logs must not contain card numbers or phone numbers','Always'],['Team','Refund requests must carry an idempotency key','Matches the file'],['Project','Amounts are stored as whole cents','When amounts are involved']].map(([level,rule,when],i)=><li key={rule} style={n(i)}><span>{t(level)}</span><div><strong>{t(rule)}</strong><small>{t(when)}</small></div><Check size={16}/></li>)}</ul>],
    ['Memories',t('Payments team'),<div className="stage-memory"><h3>{t('The payment channel repeats its callback after a timeout')}</h3><p>{t('One refund can receive two callbacks. Check the refund number before recording the amount.')}</p><dl><div><dt>{t('Code it is based on')}</dt><dd><code>internal/channel/callback.go:31-47</code></dd></div><div><dt>{t('Checked')}</dt><dd>{t('The code has not changed')}</dd></div></dl></div>],
  ] as const
  // Where a card lies: first, second or third of the deck, or its place in the row.
  const place=(i:number)=>scene.card===ALL?`row-${i}`:`deck-${(i-scene.card+3)%3}`
  const pieces=(text:string)=>language==='zh'?text.match(/[A-Za-z]+ ?|[^A-Za-z]/g)||[]:text.match(/\S+ ?/g)||[]
  return <section className="home-hero">
    <h1 className="slogan" aria-label={SCENES[0][language==='zh'?'zh':'en'].join('')}>{SCENES.map((s,k)=>{
      let i=0
      return <span key={k} className={`slogan-line ${state(k)||''}`} aria-hidden="true">{s[language==='zh'?'zh':'en'].map(part=><span key={part}>{pieces(part).map(c=><span key={i} className="slogan-piece" style={n(i++)}>{c}</span>)}</span>)}</span>
    })}</h1>
    <div className="home-sub">{SCENES.map((s,i)=><p key={s.tab} className={state(i)} aria-hidden={i!==at}>{t(s.sub)}</p>)}</div>
    {children}
    <div className="home-deck" ref={deck} onPointerMove={lean} onPointerLeave={()=>lean()}>
      <div className="deck-stack" ref={stack}>{cards.map(([name,meta,body],i)=><article key={name} className={`deck-card ${place(i)}`} onClick={()=>pick(i)}>
        <header><strong>{t(name)}</strong><small>{meta}</small><span className="deck-tools" role="img" aria-label={TOOLS.map(tool=>tool[1]).join(', ')}>{TOOLS.map(([Mark,tool],k)=><i key={tool} className={to.includes(k)?'on':undefined} style={n(k)}><Mark/></i>)}</span></header>
        {body}
      </article>)}</div>
    </div>
    <div className={`home-scenes${auto?' auto':''}${held?' held':''}`}>{SCENES.map((s,i)=><button key={s.tab} type="button" className={i===at?'on':undefined} aria-label={t(s.tab)} title={t(s.tab)} aria-pressed={i===at} onClick={()=>{setAuto(false);show(i)}}><i onAnimationEnd={()=>{if(auto&&i===at)show((i+1)%SCENES.length)}}/></button>)}</div>
  </section>
}

// What a harness does alone, and what it does with BCE.
const ROWS_VERSUS=[
  ['Team rules','Scattered over the configuration files of each tool','Kept in one place, and the same for every tool'],
  ['Experience','Lost when the session ends','Saved as project memories that the agents of the whole team use'],
  ['Code changes','Nothing tells whether earlier notes still hold','Memories tied to the changed code are marked for review'],
  ['New session','Looks for the code again and learns the project from the start','Reads the rules that apply, and one search returns the related code and memories'],
]
export function HomeVersus(){
  const {t}=useI18n()
  return <div className="home-versus" role="table" data-reveal>
    <div role="row"><span role="columnheader"/><span role="columnheader">{t('Harness alone')}</span><span role="columnheader">{t('Harness with BCE')}</span></div>
    {ROWS_VERSUS.map(([topic,alone,together],i)=><div role="row" key={topic} style={n(i)}><strong role="rowheader">{t(topic)}</strong><span role="cell">{t(alone)}</span><span role="cell">{t(together)}</span></div>)}
  </div>
}
