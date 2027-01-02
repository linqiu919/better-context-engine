import { KeyboardEvent, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown } from '../icons'

export type Option<T extends string=string>=readonly [value:T,label:string,disabled?:boolean,group?:string]
// field makes it fill a form row like an input; otherwise it is as wide as its
// widest option and looks like the search box and the buttons of a toolbar.
type Look={label:string;placeholder?:string;disabled?:boolean;invalid?:boolean;title?:string;className?:string;field?:boolean}

let count=0
const GAP=6,EDGE=12,TALLEST=320
// How wide a text is, roughly: a Chinese character takes the room of two letters.
const room=(text:string)=>text.length+(text.match(/[^\x00-\xff]/g)||[]).length

// Select is the dropdown of every page, in place of the one the browser draws.
export function Select<T extends string>({value,onChange,...rest}:Look&{value:T;options:readonly Option<T>[];onChange:(v:T)=>void}){
  return <Picker {...rest} chosen={[value]} onPick={v=>{if(v!==value)onChange(v)}}/>
}

// MultiSelect stays open while options are switched on and off.
export function MultiSelect<T extends string>({value,onChange,...rest}:Look&{value:T[];options:readonly Option<T>[];onChange:(v:T[])=>void}){
  return <Picker {...rest} multiple chosen={value} onPick={v=>onChange(value.includes(v)?value.filter(x=>x!==v):[...value,v])}/>
}

// The focus stays on the button, which names the current option to assistive
// tools. The list is fixed and rendered on <body>, because dialogs and tables clip.
function Picker<T extends string>({options,chosen,multiple,onPick,label,placeholder,disabled,invalid,title,className,field}:Look&{options:readonly Option<T>[];chosen:readonly T[];multiple?:boolean;onPick:(v:T)=>void}){
  const [id]=useState(()=>`select-${++count}`)
  const trigger=useRef<HTMLButtonElement>(null),list=useRef<HTMLDivElement>(null),typed=useRef({text:'',at:0})
  const [open,setOpen]=useState(false),[active,setActive]=useState(-1)
  const shown=options.filter(o=>chosen.includes(o[0])).map(o=>o[1]).join(', ')
  const widest=field?'':options.reduce((a,o)=>room(o[1])>room(a)?o[1]:a,placeholder||'')
  const reveal=(i:number)=>{setActive(i);list.current?.querySelector(`[data-at="${i}"]`)?.scrollIntoView({block:'nearest'})}
  const show=()=>{trigger.current?.focus({preventScroll:true});setActive(Math.max(options.findIndex(o=>chosen.includes(o[0])),0));setOpen(true)}
  const pick=(i:number)=>{const o=options[i];if(!o||o[2])return;if(!multiple)setOpen(false);onPick(o[0])}
  const step=(from:number,by:1|-1)=>{for(let i=from;i>=0&&i<options.length;i+=by)if(!options[i][2])return reveal(i)}

  useLayoutEffect(()=>{
    const el=list.current;if(!open||!el||!trigger.current)return
    const at=trigger.current.getBoundingClientRect()
    el.style.minWidth=`${at.width}px`
    const below=window.innerHeight-at.bottom-GAP-EDGE,above=at.top-GAP-EDGE
    const up=Math.min(el.scrollHeight,TALLEST)>below&&above>below
    el.style.maxHeight=`${Math.min(TALLEST,up?above:below)}px`
    el.classList.toggle('up',up)
    el.style.left=`${Math.max(EDGE,Math.min(at.left,window.innerWidth-EDGE-el.offsetWidth))}px`
    el.style.top=`${up?at.top-GAP-el.offsetHeight:at.bottom+GAP}px`
    el.querySelector(`[data-at="${active}"]`)?.scrollIntoView({block:'nearest'})
  },[open])
  useEffect(()=>{
    if(!open)return
    const hide=()=>setOpen(false)
    const onAway=(e:Event)=>{const at=e.target as Node;if(!list.current?.contains(at)&&!trigger.current?.contains(at))hide()}
    const onScroll=(e:Event)=>{if(!list.current?.contains(e.target as Node))hide()}
    document.addEventListener('pointerdown',onAway,true);document.addEventListener('scroll',onScroll,true);window.addEventListener('resize',hide)
    return()=>{document.removeEventListener('pointerdown',onAway,true);document.removeEventListener('scroll',onScroll,true);window.removeEventListener('resize',hide)}
  },[open])

  const onKey=(e:KeyboardEvent)=>{
    const act=e.key==='Enter'||e.key===' '
    if(!open){if(act||e.key==='ArrowDown'||e.key==='ArrowUp'){e.preventDefault();show()}return}
    if(e.key==='Tab'){setOpen(false);return}
    if(act)pick(active)
    // Escape closes the list only, not the dialog it stands in.
    else if(e.key==='Escape'){e.stopPropagation();setOpen(false)}
    else if(e.key==='ArrowDown')step(active+1,1)
    else if(e.key==='ArrowUp')step(active-1,-1)
    else if(e.key==='Home')step(0,1)
    else if(e.key==='End')step(options.length-1,-1)
    else if(e.key.length===1&&!e.metaKey&&!e.ctrlKey&&!e.altKey){
      const t=typed.current,text=(e.timeStamp-t.at>700?'':t.text)+e.key.toLowerCase()
      typed.current={text,at:e.timeStamp}
      const i=options.findIndex(o=>!o[2]&&o[1].toLowerCase().startsWith(text))
      if(i>=0)reveal(i)
    }else return
    e.preventDefault()
  }

  return <>
    <button ref={trigger} type="button" role="combobox" className={`select-box${field?' field':''}${className?` ${className}`:''}`} disabled={disabled} title={title||(multiple&&shown)||undefined}
      aria-label={label} aria-invalid={invalid||undefined} aria-haspopup="listbox" aria-expanded={open} aria-controls={open?id:undefined} aria-activedescendant={open&&active>=0?`${id}-${active}`:undefined}
      onClick={()=>open?setOpen(false):show()} onBlur={()=>setOpen(false)} onKeyDown={onKey} onKeyUp={e=>{if(e.key===' ')e.preventDefault()}}>
      <span><b className={shown?undefined:'empty'}>{shown||placeholder}</b>{widest&&<i aria-hidden="true">{widest}</i>}</span><ChevronDown size={14}/>
    </button>
    {open&&createPortal(<div ref={list} id={id} className="select-menu" role="listbox" aria-label={label} aria-multiselectable={multiple} onMouseDown={e=>e.preventDefault()} onClick={e=>e.stopPropagation()}>
      {options.map(([value,text,off,group],i)=>{
        const on=chosen.includes(value)
        return [group&&group!==options[i-1]?.[3]&&<small key={`g-${group}`}>{group}</small>,
          <div key={value} id={`${id}-${i}`} data-at={i} role="option" aria-selected={on} aria-disabled={off||undefined} className={i===active?'active':undefined} onPointerMove={()=>{if(!off&&i!==active)setActive(i)}} onClick={()=>pick(i)}><span>{text}</span>{on&&<Check size={15}/>}</div>]
      })}
    </div>,document.body)}
  </>
}
