import { useEffect, useRef, useState } from 'react'
import { useEscape } from './useEscape'

// usePopover opens a menu from a button; Escape and a press outside root close
// it.
export function usePopover(){
  const root=useRef<HTMLDivElement>(null),trigger=useRef<HTMLButtonElement>(null)
  const [open,setOpen]=useState(false)
  useEscape(()=>{setOpen(false);trigger.current?.focus()},false,open)
  useEffect(()=>{
    if(!open)return
    const onPointer=(e:PointerEvent)=>{if(!root.current?.contains(e.target as Node))setOpen(false)}
    document.addEventListener('pointerdown',onPointer)
    return()=>document.removeEventListener('pointerdown',onPointer)
  },[open])
  return {root,trigger,open,setOpen}
}
