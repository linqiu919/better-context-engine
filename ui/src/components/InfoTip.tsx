import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Info } from '@geist-ui/icons'

// InfoTip keeps a heading's explanation behind an "i": hover, keyboard focus
// or a tap shows it. The bubble is fixed and rendered on <body>, because the
// panels it sits in clip their overflow.
export function InfoTip({text}:{text:string}){
  const button=useRef<HTMLButtonElement>(null),bubble=useRef<HTMLDivElement>(null)
  const [open,setOpen]=useState(false)
  useLayoutEffect(()=>{
    const el=bubble.current;if(!open||!el||!button.current)return
    const at=button.current.getBoundingClientRect(),gap=4,edge=12
    el.style.left=`${Math.max(edge,Math.min(at.left+at.width/2-el.offsetWidth/2,window.innerWidth-el.offsetWidth-edge))}px`
    el.style.top=`${at.bottom+gap+el.offsetHeight>window.innerHeight?at.top-gap-el.offsetHeight:at.bottom+gap}px`
  },[open,text])
  useEffect(()=>{
    if(!open)return
    const hide=()=>setOpen(false)
    const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')hide()}
    const onPointer=(e:PointerEvent)=>{if(!button.current?.contains(e.target as Node))hide()}
    document.addEventListener('keydown',onKey);document.addEventListener('pointerdown',onPointer);document.addEventListener('scroll',hide,true)
    return()=>{document.removeEventListener('keydown',onKey);document.removeEventListener('pointerdown',onPointer);document.removeEventListener('scroll',hide,true)}
  },[open])
  return <>
    <button ref={button} type="button" className={`info-tip${open?' on':''}`} aria-label={text}
      onPointerEnter={e=>{if(e.pointerType!=='touch')setOpen(true)}} onPointerLeave={e=>{if(e.pointerType!=='touch')setOpen(false)}}
      onFocus={e=>{if(e.currentTarget.matches(':focus-visible'))setOpen(true)}} onBlur={()=>setOpen(false)}
      onClick={()=>setOpen(true)}><Info size={14}/></button>
    {open&&createPortal(<div ref={bubble} className="info-bubble" role="tooltip">{text}</div>,document.body)}
  </>
}
