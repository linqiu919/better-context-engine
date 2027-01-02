import { useEffect, useRef, useState } from 'react'

export type Problem=string|false|undefined
// Check is what the fields of a form ask: of says what is wrong with one, once
// the user has tried to submit; ok tells whether the form may be sent.
export type Check={of:(key:string)=>string|undefined;ok:()=>boolean;clear:()=>void}

// useCheck gets the problems of a form as they are at this moment, by field.
// They stay hidden until the first attempt to submit; from then on each goes
// away as soon as it is fixed. A refused attempt leads to the first field that
// is wrong, which has to carry aria-invalid.
export function useCheck(problems:Record<string,Problem>):Check{
  const [tries,setTries]=useState(0)
  const since=useRef(0)
  const wrong=Object.values(problems).some(Boolean)
  // Runs after every render: the field may be on a tab that opens first.
  useEffect(()=>{
    if(!since.current)return
    if(Date.now()-since.current>1000){since.current=0;return}
    const dialogs=document.querySelectorAll('.modal-backdrop'),form=dialogs[dialogs.length-1]||document
    const field=form.querySelector<HTMLElement>('[aria-invalid="true"]')
    if(!field)return
    since.current=0
    const folded=field.closest('details');if(folded)folded.open=true
    field.focus({preventScroll:true})
    field.scrollIntoView({block:'center',behavior:window.matchMedia('(prefers-reduced-motion: reduce)').matches?'auto':'smooth'})
  })
  return {
    of:key=>tries>0&&problems[key]||undefined,
    ok:()=>{if(wrong)since.current=Date.now();setTries(n=>wrong?n+1:0);return !wrong},
    clear:()=>{since.current=0;setTries(0)},
  }
}
