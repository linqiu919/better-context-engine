import type { ProjectMemory } from '../types'
import { useI18n } from '../i18n'

const TOP=5,NEW=30*86400000

// MemoryUse shows which of a team's memories agents got in the last 30 days,
// which people found outdated and which nobody needed.
export function MemoryUse({memories,onOpen}:{memories:ProjectMemory[];onOpen:()=>void}){
  const {t}=useI18n()
  const used=memories.filter(m=>m.uses>0).sort((a,b)=>b.uses-a.uses),wrong=memories.filter(m=>m.wrong>0).sort((a,b)=>b.wrong-a.wrong)
  const idle=memories.filter(m=>m.uses===0&&m.status==='active'&&Date.now()-Date.parse(m.created_at)>NEW).sort((a,b)=>a.created_at.localeCompare(b.created_at))
  const name=(m:ProjectMemory)=><a href="#memory" title={m.title} onClick={e=>{e.preventDefault();onOpen()}}>{m.title}</a>
  const more=(n:number)=>n>TOP&&<p className="chart-empty">{t('and {n} more',{n:n-TOP})}</p>
  return <section className="memory-use"><h2>{t('Memories, last 30 days')}</h2><div>
    <div><h3>{t('Given most')}</h3>{used.length?<ul className="project-bars">{used.slice(0,TOP).map(m=><li key={m.id} className={`k-${m.kind}`}>{name(m)}<span>{m.uses.toLocaleString('en')}</span><i><u style={{width:`${m.uses/used[0].uses*100}%`}}/></i></li>)}</ul>:<p className="chart-empty">{t('Agents have not been given any.')}</p>}</div>
    <div><h3>{t('Reported as outdated')}</h3>{wrong.length?<><ul>{wrong.slice(0,TOP).map(m=><li key={m.id}>{name(m)}<span>{t('{n} people',{n:m.wrong})}</span></li>)}</ul>{more(wrong.length)}</>:<p className="chart-empty">{t('Nobody has reported any.')}</p>}</div>
    <div><h3>{t('Never given')}</h3>{idle.length?<><ul>{idle.slice(0,TOP).map(m=><li key={m.id}>{name(m)}<span>{m.project}</span></li>)}</ul>{more(idle.length)}</>:<p className="chart-empty">{t('Every one was of use, or is new.')}</p>}</div>
  </div></section>
}
