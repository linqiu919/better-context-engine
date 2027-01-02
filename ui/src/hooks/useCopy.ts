import { useEffect, useRef, useState } from 'react'
import { toast } from '../components/Toasts'

// fallbackCopy writes text via a temporary offscreen textarea and
// document.execCommand('copy') so copying still works on self-hosted HTTP
// origins where navigator.clipboard is unavailable (non-secure context).
function fallbackCopy(text:string):boolean{
  if(typeof document==='undefined')return false
  const prevActive=document.activeElement as HTMLElement|null
  const el=document.createElement('textarea')
  el.value=text
  el.readOnly=true
  el.setAttribute('aria-hidden','true')
  el.tabIndex=-1
  el.style.position='fixed'
  el.style.top='0'
  el.style.left='0'
  el.style.width='2px'
  el.style.height='2px'
  el.style.padding='0'
  el.style.border='0'
  el.style.outline='none'
  el.style.boxShadow='none'
  el.style.background='transparent'
  el.style.opacity='0'
  el.style.fontSize='16px'
  // Mount inside an active dialog when present so modal focus traps don't
  // steal focus back before execCommand('copy') reads the selection.
  const host=prevActive?.closest?.('[role="dialog"]')||document.body
  host.appendChild(el)
  let ok=false
  try{
    el.focus({preventScroll:true})
    el.select()
    el.setSelectionRange(0,text.length)
    ok=document.execCommand('copy')
  }catch{
    ok=false
  }finally{
    host.removeChild(el)
    if(prevActive&&typeof prevActive.focus==='function'){
      try{prevActive.focus({preventScroll:true})}catch{}
    }
  }
  return ok
}

async function writeClipboard(text:string):Promise<boolean>{
  if(typeof navigator!=='undefined'&&navigator.clipboard?.writeText&&window.isSecureContext){
    try{
      await navigator.clipboard.writeText(text)
      return true
    }catch{
      // Fall through to legacy execCommand path if Clipboard API is denied.
    }
  }
  return fallbackCopy(text)
}

// useCopy writes text to the clipboard and flips `copied` for 1.6s so the
// caller can swap its button label/icon; a failure is said in a toast.
// A repeat copy restarts the 1.6s window and the timer dies with the caller.
export function useCopy():[boolean,(text:string)=>Promise<void>]{
  const [copied,setCopied]=useState(false)
  const timer=useRef<number>()
  useEffect(()=>()=>window.clearTimeout(timer.current),[])
  const copy=async(text:string)=>{
    if(await writeClipboard(text)){
      setCopied(true)
      window.clearTimeout(timer.current)
      timer.current=window.setTimeout(()=>setCopied(false),1600)
    }else toast.error('Could not copy. Select the text and copy it by hand.')
  }
  return [copied,copy]
}
