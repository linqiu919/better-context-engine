import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { CheckInCircle, Info, Warning, X } from '../icons'
import { useI18n } from '../i18n'

type Kind='ok'|'error'|'info'
type Item={id:number;kind:Kind;text:string;turn:number}
const SHOWN=3,STAY:Record<Kind,number>={ok:2600,info:3200,error:6000}
const ICONS={ok:CheckInCircle,info:Info,error:Warning}

let items:Item[]=[],count=0,tell:(items:Item[])=>void=()=>{}
const set=(next:Item[])=>{items=next;tell(next)}
// The same words again keep their place and start over, rather than pile up.
const put=(kind:Kind,text:string)=>{
  if(!text)return
  const same=items.find(i=>i.text===text&&i.kind===kind)
  set(same?items.map(i=>i===same?{...i,turn:i.turn+1}:i):[...items,{id:++count,kind,text,turn:0}].slice(-SHOWN))
}

// toast says how an action on the page went, from anywhere in the console. What
// is wrong with a field of a form is said in the form, and a list that did not
// load says so in its place. Texts are translated when shown.
export const toast={
  ok:(text:string)=>put('ok',text),
  info:(text:string)=>put('info',text),
  error:(e:unknown)=>put('error',e instanceof Error?e.message:String(e)),
}

// Toasts shows them at the top of the window, above every dialog.
export function Toasts(){
  const [shown,setShown]=useState(items)
  useEffect(()=>{tell=setShown;setShown(items);return()=>{tell=()=>{}}},[])
  return createPortal(<div className="toasts" aria-live="polite">{shown.map(i=><Toast key={i.id} item={i}/>)}</div>,document.body)
}

function Toast({item:{id,kind,text,turn}}:{item:Item}){
  const {t}=useI18n()
  const [held,setHeld]=useState(false),[going,setGoing]=useState(false)
  useEffect(()=>{
    if(held)return
    setGoing(false)
    const timer=window.setTimeout(()=>setGoing(true),STAY[kind])
    return()=>window.clearTimeout(timer)
  },[held,turn,kind])
  useEffect(()=>{
    if(!going)return
    const timer=window.setTimeout(()=>set(items.filter(i=>i.id!==id)),200)
    return()=>window.clearTimeout(timer)
  },[going,id])
  const Icon=ICONS[kind]
  return <div className={`toast ${kind}${going?' going':''}`} role={kind==='error'?'alert':'status'} onMouseEnter={()=>setHeld(true)} onMouseLeave={()=>setHeld(false)}>
    <Icon key={turn} size={18}/><p>{t(text)}</p>
    {kind==='error'&&<button type="button" aria-label={t('Close')} onClick={()=>setGoing(true)}><X size={14}/></button>}
  </div>
}
