import { useEffect, useRef, useState } from 'react'
import { ChevronDown } from '@geist-ui/icons'

export type Notice={key:string;tone:'warn'|'bad';title:string;text:string;action:string;onAction:()=>void}

// NoticeMenu sits beside a page title and lists what needs attention, each
// with the way to act on it. It is absent when there is nothing to do.
export function NoticeMenu({label,items}:{label:string;items:Notice[]}){
  const root=useRef<HTMLDivElement>(null),trigger=useRef<HTMLButtonElement>(null)
  const [open,setOpen]=useState(false)
  useEffect(()=>{
    if(!open)return
    const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'){setOpen(false);trigger.current?.focus()}}
    const onPointer=(e:PointerEvent)=>{if(!root.current?.contains(e.target as Node))setOpen(false)}
    document.addEventListener('keydown',onKey);document.addEventListener('pointerdown',onPointer)
    return()=>{document.removeEventListener('keydown',onKey);document.removeEventListener('pointerdown',onPointer)}
  },[open])
  if(!items.length)return null
  const tone=items.some(i=>i.tone==='bad')?'bad':'warn'
  return <div className="notice-menu" ref={root}>
    <button ref={trigger} type="button" className="notice-trigger" aria-expanded={open} onClick={()=>setOpen(v=>!v)}><i className={`status-dot ${tone}`}/>{label}<ChevronDown size={13}/></button>
    {open&&<ul>{items.map(i=><li key={i.key}>
      <i className={`status-dot ${i.tone}`}/>
      <div><strong>{i.title}</strong><small>{i.text}</small></div>
      <button type="button" className="text-link strong" onClick={()=>{setOpen(false);i.onAction()}}>{i.action}</button>
    </li>)}</ul>}
  </div>
}
