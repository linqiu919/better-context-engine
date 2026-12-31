import type { Language } from '../i18n'

export const compact=(v:number)=>Intl.NumberFormat('en',{notation:'compact',maximumFractionDigits:1}).format(Number.isFinite(v)?v:0)
export const bytes=(v:number)=>{if(!Number.isFinite(v)||v<=0)return'0 B';const u=['B','KB','MB','GB','TB'];const i=Math.max(0,Math.min(u.length-1,Math.floor(Math.log(v)/Math.log(1024))));return`${(v/1024**i).toFixed(i?1:0)} ${u[i]}`}
export const ms=(v:number)=>{const n=Number.isFinite(v)?v:0;return n>=1000?`${(n/1000).toFixed(2)} s`:`${Math.round(n)} ms`}
export const short=(v:string)=>v?v.length>10?`${v.slice(0,8)}…`:v:'—'
// SITE_TZ pins every rendered timestamp to Beijing time regardless of the
// browser's zone: anti-fingerprinting browsers report UTC, which showed
// times 8 hours early.
export const SITE_TZ='Asia/Shanghai'
export const formatDate=(v:string,language:Language)=>{if(!v)return'—';const d=new Date(v);if(Number.isNaN(d.getTime()))return'—';return new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{month:'short',day:'2-digit',hour:'2-digit',minute:'2-digit',timeZone:SITE_TZ}).format(d)}
// formatFull adds the year and the seconds, for detail views.
export const formatFull=(v:string,language:Language)=>{const at=Date.parse(v);return Number.isNaN(at)?'—':new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{dateStyle:'medium',timeStyle:'medium',timeZone:SITE_TZ}).format(at)}
// formatStamp has the seconds but not the year, for rows of a log.
export const formatStamp=(v:string,language:Language)=>{const at=Date.parse(v);return Number.isNaN(at)?'—':new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hourCycle:'h23',timeZone:SITE_TZ}).format(at)}
// formatRecent names today and yesterday instead of dating them.
export const formatRecent=(v:string,language:Language)=>{
  const at=Date.parse(v);if(Number.isNaN(at))return'—'
  const day=(ms:number)=>Math.floor((ms+8*3600000)/86400000),ago=day(at)-day(Date.now())
  if(ago!==0&&ago!==-1)return formatDate(v,language)
  const name=new Intl.RelativeTimeFormat(language==='zh'?'zh-CN':'en',{numeric:'auto'}).format(ago,'day')
  return `${language==='zh'?name:name[0].toUpperCase()+name.slice(1)} ${clock(at,language)}`
}
// formatDay formats a server Beijing calendar day ("YYYY-MM-DD") without a
// clock suffix so UTC-midnight parsing never renders a bogus "08:00".
export const formatDay=(v:string,language:Language)=>{if(!v)return'—';const m=/^(\d{4})-(\d{2})-(\d{2})/.exec(v);if(!m)return'—';const epoch=Date.UTC(Number(m[1]),Number(m[2])-1,Number(m[3]));if(Number.isNaN(epoch))return'—';return new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{year:'numeric',month:'short',day:'2-digit',timeZone:'UTC'}).format(epoch)}
// clock formats a timestamp as HH:MM for chart axes and tooltips.
export const clock=(v:number,language:Language)=>Number.isFinite(v)?new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{hour:'2-digit',minute:'2-digit',timeZone:SITE_TZ}).format(v):'—'
// maskToken hides the middle 16 characters of the personal token; the copy
// button still writes the full plaintext to the clipboard.
export const maskToken=(v:string)=>{if(v.length<=20)return v;const keep=v.length-16,front=Math.ceil(keep/2);return `${v.slice(0,front)}${'•'.repeat(16)}${v.slice(front+16)}`}

// projectLabel is how a console project row is named in prose: the bare
// name, or "name (branch)" once a git-aware client reported the branch.
export const projectLabel=(name:string,branch?:string)=>branch?`${name} (${branch})`:name
