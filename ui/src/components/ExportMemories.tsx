import { useState } from 'react'
import { createPortal } from 'react-dom'
import { Select } from './Select'
import { Button } from './Button'
import type { MemoryKind, MemoryList, ProjectMemory } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { KINDS, KIND_KEYS, notice, teamName } from '../lib/memories'
import { Choice } from './FormModal'
import { TextSwap } from './TextSwap'
import { useEscape } from '../hooks/useEscape'

const FILE='AGENTS.md'

// ExportMemories turns the settled memories of a project into text for the
// AGENTS.md of its repository. The user puts it there; nothing is changed here.
export function ExportMemories({list,memories,onClose}:{list:MemoryList;memories:ProjectMemory[];onClose:()=>void}){
  const {t}=useI18n()
  useEscape(onClose)
  const [copied,copy]=useCopy()
  const current=memories.filter(m=>m.status!=='archived'),count=(key:string)=>current.filter(m=>m.project_key===key).length
  const projects=[...new Map(current.map(m=>[m.project_key,m.project]))].sort((a,b)=>count(b[0])-count(a[0]))
  const [about,setAbout]=useState(projects[0]?.[0]||'')
  const all=current.filter(m=>m.project_key===about)
  const team=all.find(m=>m.team_id)?.team_id,both=!!team&&all.some(m=>!m.team_id)
  const [own,setOwn]=useState(false)
  const inScope=all.filter(m=>!both||own||m.team_id)
  // What only an agent has confirmed or somebody should look at is not settled.
  const settled=inScope.filter(m=>m.status==='active'&&m.confirmed_by==='user'&&!notice(m)?.todo&&!m.wrong&&(m.check?.state||'same')==='same')
  const [kinds,setKinds]=useState<MemoryKind[]>(['convention'])
  const text=KIND_KEYS.filter(k=>kinds.includes(k)).map(k=>[k,settled.filter(m=>m.kind===k)] as const).filter(([,found])=>found.length>0)
    .map(([k,found])=>`## ${t(KINDS[k][0])}\n\n${found.map(m=>[`- **${m.title}**`,...m.body.split('\n'),t('Reason: {reason}',{reason:m.reason})].map((line,i)=>i&&line?'  '+line:line).filter(Boolean).join('\n')).join('\n')}\n`).join('\n')
  const download=()=>{
    const url=URL.createObjectURL(new Blob([text],{type:'text/markdown;charset=utf-8'})),a=document.createElement('a')
    a.href=url;a.download=FILE;a.click();URL.revokeObjectURL(url)
  }
  // The header it is opened from is a layer of its own, under the menu.
  return createPortal(<div className="modal-backdrop" onClick={onClose}><div className="modal-card wide" role="dialog" aria-modal="true" aria-label={t('Export as AGENTS.md')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Export as AGENTS.md')}</h3>
    <p className="modal-text">{t('For your repository: agents without BCE read it there. The memories stay as they are.')}</p>
    <div className="modal-form memory-export">
      {projects.length>1&&<div className="modal-field"><span>{t('Project')}</span><Select field label={t('Project')} value={about} options={projects} onChange={setAbout}/></div>}
      {both&&<Choice label={t('Memories')} value={own?'all':'team'} options={[['team',teamName(list,t,team)],['all',t('Mine as well')]]} onChange={v=>setOwn(v==='all')}/>}
      <div className="rule-scopes memory-kinds" role="group" aria-label={t('Kind')}>{KIND_KEYS.map(k=><button key={k} type="button" className={`k-${k}`} aria-pressed={kinds.includes(k)} onClick={()=>setKinds(cur=>cur.includes(k)?cur.filter(v=>v!==k):[...cur,k])}>{t(KINDS[k][0])} {settled.filter(m=>m.kind===k).length}</button>)}</div>
        <textarea className="rule-input mono" readOnly rows={14} aria-label={FILE} value={text} placeholder={t('Nothing of this kind is settled yet.')}/>
        {inScope.length>settled.length&&<p className="modal-hint">{t('{n} are left out: nobody has confirmed them, or they need a look first.',{n:inScope.length-settled.length})}</p>}
    </div>
    <div className="modal-actions"><Button auto scale={.8} autoFocus onClick={onClose}>{t('Close')}</Button><Button auto scale={.8} disabled={!text} onClick={download}>{t('Download')}</Button><Button auto scale={.8} type="secondary" disabled={!text} onClick={()=>void copy(text)}><TextSwap text={t(copied?'Copied':'Copy')}/></Button></div>
  </div></div>,document.querySelector('.app-shell')||document.body)
}
