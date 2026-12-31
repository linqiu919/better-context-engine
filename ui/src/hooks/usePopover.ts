import { useEffect, useRef, useState } from 'react'

// usePopover opens a menu from a button; Escape and a press outside root close
// it.
export function usePopover(){
  const root=useRef<HTMLDivElement>(null),trigger=useRef<HTMLButtonElement>(null)
  const [open,setOpen]=useState(false)
  useEffect(()=>{
    if(!open)return
    const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'){setOpen(false);trigger.current?.focus()}}
    const onPointer=(e:PointerEvent)=>{if(!root.current?.contains(e.target as Node))setOpen(false)}
    document.addEventListener('keydown',onKey);document.addEventListener('pointerdown',onPointer)
    return()=>{document.removeEventListener('keydown',onKey);document.removeEventListener('pointerdown',onPointer)}
  },[open])
  return {root,trigger,open,setOpen}
}
