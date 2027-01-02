import { flushSync } from 'react-dom'

// prefersReducedMotion mirrors the CSS media query so scripted scrolling and
// copy rotation can degrade the same way the stylesheet does.
export const prefersReducedMotion=()=>window.matchMedia('(prefers-reduced-motion: reduce)').matches

type Names=[HTMLElement,string][]
// transition animates what change does to the page. Elements named the same
// before and after it turn into each other.
function transition(before:Names,change:()=>void,after:()=>Names){
  const doc=document as Document&{startViewTransition?:(run:()=>void)=>{finished:Promise<unknown>}}
  if(!doc.startViewTransition||prefersReducedMotion()){change();return}
  const name=(list:Names,on:boolean)=>list.forEach(([el,v])=>{el.style.viewTransitionName=on?v:''})
  let next:Names=[]
  name(before,true)
  doc.startViewTransition(()=>{name(before,false);flushSync(change);next=after();name(next,true)}).finished.finally(()=>name(next,false))
}

// morph lets one element grow into another, such as a card into its panel. That
// is how the other one enters: its own entrance must not play after it.
export const morph=(from:HTMLElement|null|undefined,change:()=>void,to:()=>HTMLElement|null|undefined)=>{
  const named=(el:HTMLElement|null|undefined):Names=>el?[[el,'opened']]:[]
  transition(named(from),change,()=>{const el=to();if(el)el.style.animation='none';return named(el)})
}

// rearrange lets everything with an attribute data-item move to its new place.
// Of long lists only what is on screen moves.
export const rearrange=(root:HTMLElement|null,change:()=>void)=>{
  const items=():Names=>[...root?.querySelectorAll<HTMLElement>('[data-item]')||[]].filter(el=>{const r=el.getBoundingClientRect();return r.bottom>0&&r.top<innerHeight}).slice(0,60).map(el=>[el,`item-${el.dataset.item}`])
  transition(items(),change,items)
}
