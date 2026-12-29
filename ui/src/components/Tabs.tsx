import { useRef } from 'react'

export type TabItem<T extends string>={key:T;label:string;count?:number;dot?:string}

// Tabs switches the sections of a page. dot names the reason for the blue
// marker (unsaved edits); count is a badge. Arrow keys move between tabs.
export function Tabs<T extends string>({value,items,label,onChange}:{value:T;items:TabItem<T>[];label:string;onChange:(key:T)=>void}){
  const ref=useRef<HTMLDivElement>(null)
  const move=(e:React.KeyboardEvent)=>{
    const step=e.key==='ArrowRight'?1:e.key==='ArrowLeft'?-1:0
    if(!step)return
    e.preventDefault()
    const at=(items.findIndex(i=>i.key===value)+step+items.length)%items.length
    onChange(items[at].key);(ref.current?.children[at] as HTMLElement|undefined)?.focus()
  }
  return <div className="page-tabs" role="tablist" aria-label={label} ref={ref} onKeyDown={move}>
    {items.map(i=><button key={i.key} type="button" role="tab" aria-selected={i.key===value} tabIndex={i.key===value?0:-1} onClick={()=>onChange(i.key)}>
      {i.label}{!!i.count&&<span className="page-tab-count">{i.count}</span>}{i.dot&&<i role="img" aria-label={i.dot}/>}
    </button>)}
  </div>
}
