import type { Language } from '../i18n'

export const compact=(v:number)=>Intl.NumberFormat('en',{notation:'compact',maximumFractionDigits:1}).format(Number.isFinite(v)?v:0)
export const bytes=(v:number)=>{if(!Number.isFinite(v)||v<=0)return'0 B';const u=['B','KB','MB','GB','TB'];const i=Math.max(0,Math.min(u.length-1,Math.floor(Math.log(v)/Math.log(1024))));return`${(v/1024**i).toFixed(i?1:0)} ${u[i]}`}
export const ms=(v:number)=>{const n=Number.isFinite(v)?v:0;return n>=1000?`${(n/1000).toFixed(2)} s`:`${Math.round(n)} ms`}
// money shows US dollars; single model calls cost far less than a cent.
export const money=(v:number)=>`$${v===0?'0':v>=1?v.toFixed(2):v>=.01?v.toFixed(3):v.toFixed(Math.min(9,1-Math.floor(Math.log10(v)))).replace(/0+$/,'')}`
export const short=(v:string)=>v?v.length>10?`${v.slice(0,8)}…`:v:'—'
// SITE_TZ pins every rendered timestamp to Beijing time regardless of the
// browser's zone: anti-fingerprinting browsers report UTC, which showed
// times 8 hours early.
export const SITE_TZ='Asia/Shanghai'
const dated=(at:number,language:Language,options:Intl.DateTimeFormatOptions,timeZone=SITE_TZ)=>new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{...options,hourCycle:'h23',timeZone}).format(at)
const DAY:Intl.DateTimeFormatOptions={month:'short',day:'numeric'},YEAR:Intl.DateTimeFormatOptions={...DAY,year:'numeric'},TIME:Intl.DateTimeFormatOptions={hour:'2-digit',minute:'2-digit'}
// The console writes a moment in two ways only: formatRecent in lists and
// sentences, formatFull in detail views.
// formatRecent names today and yesterday, dates other days, and gives the year
// in place of the time once a moment is more than half a year away.
export const formatRecent=(v:string,language:Language)=>{
  const at=Date.parse(v);if(Number.isNaN(at))return'—'
  const day=(ms:number)=>Math.floor((ms+8*3600000)/86400000),ago=day(at)-day(Date.now())
  if(Math.abs(ago)>180)return dated(at,language,YEAR)
  if(ago!==0&&ago!==-1)return dated(at,language,{...DAY,...TIME})
  const name=new Intl.RelativeTimeFormat(language==='zh'?'zh-CN':'en',{numeric:'auto'}).format(ago,'day')
  return `${language==='zh'?name:name[0].toUpperCase()+name.slice(1)} ${clock(at,language)}`
}
// formatFull has the year and the seconds.
export const formatFull=(v:string,language:Language)=>{const at=Date.parse(v);return Number.isNaN(at)?'—':dated(at,language,{...YEAR,...TIME,second:'2-digit'})}
// formatDay formats a server Beijing calendar day ("YYYY-MM-DD") without a
// clock suffix so UTC-midnight parsing never renders a bogus "08:00".
export const formatDay=(v:string,language:Language)=>{const m=/^(\d{4})-(\d{2})-(\d{2})/.exec(v||'');return m?dated(Date.UTC(Number(m[1]),Number(m[2])-1,Number(m[3])),language,YEAR,'UTC'):'—'}
// chartDay names a UTC-midnight day on a chart axis.
export const chartDay=(v:number,language:Language)=>dated(v,language,DAY,'UTC')
// clock formats a timestamp as HH:MM for chart axes and tooltips.
export const clock=(v:number,language:Language)=>Number.isFinite(v)?dated(v,language,TIME):'—'
// maskToken hides the middle 16 characters of the personal token; the copy
// button still writes the full plaintext to the clipboard.
export const maskToken=(v:string)=>{if(v.length<=20)return v;const keep=v.length-16,front=Math.ceil(keep/2);return `${v.slice(0,front)}${'•'.repeat(16)}${v.slice(front+16)}`}

// projectLabel is how a console project row is named in prose: the bare
// name, or "name (branch)" once a git-aware client reported the branch.
export const projectLabel=(name:string,branch?:string)=>branch?`${name} (${branch})`:name
