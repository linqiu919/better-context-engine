import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown } from '@geist-ui/icons'
import { useI18n } from '../i18n'

export type RowAction={label:string;danger?:boolean;disabled?:boolean;onAction:()=>void}

// RowMenu holds the actions a table row has no room for. The list is fixed and
// rendered on <body>, because table cells and their wrapper clip.
export function RowMenu({items}:{items:RowAction[]}){
  const {t}=useI18n()
  const trigger=useRef<HTMLButtonElement>(null),list=useRef<HTMLUListElement>(null)
  const [open,setOpen]=useState(false)
  useLayoutEffect(()=>{
    const el=list.current;if(!open||!el||!trigger.current)return
    const at=trigger.current.getBoundingClientRect(),gap=6,edge=12
    el.style.left=`${Math.max(edge,at.right-el.offsetWidth)}px`
    el.style.top=`${at.bottom+gap+el.offsetHeight>window.innerHeight-edge?at.top-gap-el.offsetHeight:at.bottom+gap}px`
    el.querySelector('button')?.focus({preventScroll:true})
  },[open])
  useEffect(()=>{
    if(!open)return
    const hide=()=>setOpen(false)
    const inside=(node:EventTarget|null)=>!!list.current?.contains(node as Node)||!!trigger.current?.contains(node as Node)
    const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'){hide();trigger.current?.focus()}}
    const onAway=(e:Event)=>{if(!inside(e.target))hide()}
    document.addEventListener('keydown',onKey);document.addEventListener('pointerdown',onAway);document.addEventListener('focusin',onAway)
    document.addEventListener('scroll',hide,true);window.addEventListener('resize',hide)
    return()=>{
      document.removeEventListener('keydown',onKey);document.removeEventListener('pointerdown',onAway);document.removeEventListener('focusin',onAway)
      document.removeEventListener('scroll',hide,true);window.removeEventListener('resize',hide)
    }
  },[open])
  return <>
    <button ref={trigger} type="button" className="text-link row-menu-trigger" aria-expanded={open} onClick={()=>setOpen(v=>!v)}>{t('More')}<ChevronDown size={12}/></button>
    {open&&createPortal(<ul ref={list} className="row-menu">{items.map(i=><li key={i.label}>
      <button type="button" className={i.danger?'danger':undefined} disabled={i.disabled} onClick={()=>{setOpen(false);i.onAction()}}>{i.label}</button>
    </li>)}</ul>,document.body)}
  </>
}
