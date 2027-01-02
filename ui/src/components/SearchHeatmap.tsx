import { PointerEvent, useState } from 'react'
import { useI18n } from '../i18n'
import { formatDay } from '../lib/format'

export type ProjectUsageDay={day:string;count:number}
const DAY=86400000,WEEKS=53
const iso=(v:number)=>new Date(v).toISOString().slice(0,10)
// today is the server's calendar day (Beijing), kept as a UTC midnight.
const today=()=>{const d=new Date(Date.now()+8*3600000);return Date.UTC(d.getUTCFullYear(),d.getUTCMonth(),d.getUTCDate())}

// searchesSince adds up the searches of the last days, today included.
export const searchesSince=(rows:ProjectUsageDay[],days:number)=>{const from=iso(today()-(days-1)*DAY);return rows.reduce((n,r)=>r.day>=from?n+r.count:n,0)}

// lastDays names the last n days, today last.
export const lastDays=(n:number)=>Array.from({length:n},(_,i)=>iso(today()-(n-1-i)*DAY))

// SearchHeatmap shows a year of searches, a column for each week from Monday.
// The four shades split the days in use into quarters, so that one busy day
// does not wash out the others.
export function SearchHeatmap({rows}:{rows:ProjectUsageDay[]}){
  const {t,language}=useI18n()
  const [tip,setTip]=useState<{x:number;y:number;day:string;count:number}|null>(null)
  const now=today(),first=now-((new Date(now).getUTCDay()+6)%7)*DAY-(WEEKS-1)*7*DAY
  const counts=new Map(rows.map(r=>[r.day,r.count]))
  const used=rows.filter(r=>r.day>=iso(first)&&r.count>0).map(r=>r.count).sort((a,b)=>a-b)
  const steps=[.25,.5,.75].map(q=>used[Math.ceil(used.length*q)-1]||0)
  const level=(n:number)=>n?1+steps.filter(s=>n>s).length:0
  const total=used.reduce((a,b)=>a+b,0)
  const date=(options:Intl.DateTimeFormatOptions,v:number)=>new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{...options,timeZone:'UTC'}).format(v)
  const month=(w:number)=>new Date(first+w*7*DAY).getUTCMonth()
  // A month is named above its first whole week; the one cut off at the left
  // only when the next name leaves room.
  const named=(w:number)=>w===0?month(0)===month(2):month(w)!==month(w-1)
  const hover=(e:PointerEvent<HTMLDivElement>)=>{
    const cell=(e.target as HTMLElement).closest<HTMLElement>('[data-day]')
    if(!cell){setTip(null);return}
    const box=e.currentTarget.getBoundingClientRect(),r=cell.getBoundingClientRect(),day=cell.dataset.day!
    if(tip?.day!==day)setTip({x:r.left+r.width/2-box.left,y:r.top-box.top,day,count:counts.get(day)||0})
  }
  const summary=total?t('{n} searches on {d} days in the past year',{n:total.toLocaleString('en'),d:used.length}):t('No searches in the past year')
  return <section className="heatmap">
    <header><h2>{t('Search activity')}</h2><p>{summary}</p></header>
    <div className="heat-body" onPointerOver={hover} onPointerLeave={()=>setTip(null)}>
      <div className="heat-days" aria-hidden="true">{[0,2,4].map(d=><span key={d} style={{gridRow:d+1}}>{date({weekday:'short'},first+d*DAY)}</span>)}</div>
      <div className="heat-weeks" role="img" aria-label={`${t('Search activity')}: ${summary}`}>{Array.from({length:WEEKS},(_,w)=><div key={w} style={{'--i':w} as React.CSSProperties}>
        {named(w)&&<span>{date({month:'short'},first+w*7*DAY)}</span>}
        {Array.from({length:7},(_,d)=>{const at=first+(w*7+d)*DAY,day=iso(at);return at<=now&&<i key={d} data-day={day} data-level={level(counts.get(day)||0)}/>})}
      </div>)}</div>
      {tip&&<div className="heat-tip" style={{left:`clamp(86px, ${tip.x}px, 100% - 86px)`,top:tip.y}}>{formatDay(tip.day,language)}<b>{tip.count?t('{n} searches',{n:tip.count.toLocaleString('en')}):t('No searches')}</b></div>}
    </div>
    <div className="heat-legend" aria-hidden="true">{t('Least')}{[0,1,2,3,4].map(l=><i key={l} data-level={l}/>)}{t('Most')}</div>
  </section>
}
