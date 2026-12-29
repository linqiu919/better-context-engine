import { useGlide } from '../hooks/useGlide'

// Segmented picks one of a few values; the active block slides between them.
export function Segmented<T extends string|number>({value,options,label,large,onChange}:{value:T;options:readonly (readonly [T,string])[];label:string;large?:boolean;onChange:(v:T)=>void}){
  const glide=useGlide<HTMLDivElement>('button',[value,options.length],{hover:false})
  return <div className={`scope-switch glide${large?' large':''}`} ref={glide.ref} role="group" aria-label={label}>
    {glide.layer}
    {options.map(([v,text])=><button key={v} type="button" className={value===v?'active':''} aria-pressed={value===v} onClick={()=>onChange(v)}>{text}</button>)}
  </div>
}
