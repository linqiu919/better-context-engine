import { useEffect, useRef } from 'react'

type Layer={close:()=>void;busy:boolean}
const layers:{current:Layer}[]=[]
const onKey=(e:KeyboardEvent)=>{
  const top=layers[layers.length-1]?.current
  if(e.key==='Escape'&&top&&!top.busy)top.close()
}

// useEscape closes what is open on Escape: of several things over each other
// only the one on top, and nothing while that one is busy. open is for what
// stays mounted while it is closed.
export function useEscape(onClose:()=>void,busy=false,open=true){
  const layer=useRef<Layer>({close:onClose,busy})
  layer.current={close:onClose,busy}
  useEffect(()=>{
    if(!open)return
    if(!layers.length)document.addEventListener('keydown',onKey)
    layers.push(layer)
    return()=>{
      layers.splice(layers.indexOf(layer),1)
      if(!layers.length)document.removeEventListener('keydown',onKey)
    }
  },[open])
}
