import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button } from '@geist-ui/core'
import { ChevronDown } from '../icons'
import { useI18n } from '../i18n'

export type RowAction={label:string;icon:React.ReactNode;title?:string;danger?:boolean;disabled?:boolean;loading?:boolean;onAction:()=>void}

// RowActions are the buttons at the end of a table row. The most used ones stay
// in the row; more than `max` keep the rest in a menu.
export function RowActions({items,max=3}:{items:RowAction[];max?:number}){
  const shown=items.length>max?max-1:items.length
  return <div className="row-actions">
    {items.slice(0,shown).map(i=><Button key={i.label} auto scale={.62} ghost type={i.danger?'error':'default'} icon={i.icon} title={i.title} loading={i.loading} disabled={i.disabled} onClick={i.onAction}>{i.label}</Button>)}
    {items.length>shown&&<RowMenu items={items.slice(shown)}/>}
  </div>
}

// RowMenu holds the actions a table row has no room for. The list is fixed and
// rendered on <body>, because table cells and their wrapper clip.
export function RowMenu({items,label,scale=.62}:{items:RowAction[];label?:string;scale?:number}){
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
    <Button ref={trigger} auto scale={scale} ghost={!label} iconRight={<ChevronDown/>} aria-expanded={open} onClick={()=>setOpen(v=>!v)}>{label||t('More')}</Button>
    {open&&createPortal(<ul ref={list} className="row-menu">{items.map(i=><li key={i.label}>
      <button type="button" className={i.danger?'danger':undefined} disabled={i.disabled} title={i.title} onClick={()=>{setOpen(false);i.onAction()}}>{i.icon}{i.label}</button>
    </li>)}</ul>,document.body)}
  </>
}
