import { useRef } from 'react'

// useReveal names the class of settings shown only while a switch is on: they
// move in when it is turned on, but not when the page opens with it on.
export function useReveal(open:boolean){
  const wasOff=useRef(false)
  if(!open)wasOff.current=true
  return wasOff.current?'reveal':undefined
}
