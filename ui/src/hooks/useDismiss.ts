import { useEffect, useRef } from 'react'
import { useEscape } from './useEscape'

// useDismiss closes a panel that stands beside a list on Escape and on a click
// on an empty part of the page. Controls keep their own meaning, so another card
// opens in place of this one, and what lies above the panel is left alone. A
// click that began inside, such as a selection drawn out of it, does not count.
export function useDismiss<T extends HTMLElement>(onClose:()=>void){
  const ref=useRef<T>(null)
  // Not every dialog closes on Escape, such as one that shows a link only once.
  useEscape(()=>{if(!document.querySelector('.modal-backdrop'))onClose()})
  useEffect(()=>{
    let inside=false
    const onDown=(e:PointerEvent)=>{inside=!!ref.current?.contains(e.target as Node)}
    const onClick=(e:MouseEvent)=>{
      const at=e.target as HTMLElement
      if(!inside&&!ref.current?.contains(at)&&!at.closest('button,a,input,select,textarea,label,summary,[role="dialog"],.modal-backdrop,.toasts'))onClose()
    }
    document.addEventListener('pointerdown',onDown);document.addEventListener('click',onClick)
    return()=>{document.removeEventListener('pointerdown',onDown);document.removeEventListener('click',onClick)}
  },[onClose])
  return ref
}
