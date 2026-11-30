import { useEffect, useRef, useState } from 'react'
import { ChevronDown } from '@geist-ui/icons'
import { useI18n } from '../i18n'

// Keep the selected branch separate from the search text: typing must never
// submit an arbitrary ref or silently change the branch selected for import.
export function BranchSelect({branches,defaultBranch,imported,value,disabled,onChange}:{branches:string[];defaultBranch?:string;imported:string[];value:string;disabled:boolean;onChange:(branch:string)=>void}) {
  const {t}=useI18n()
  const [open,setOpen]=useState(false),[query,setQuery]=useState(''),[active,setActive]=useState(0)
  const options=branches.filter(branch=>branch.toLowerCase().includes(query.trim().toLowerCase()))
  const list=useRef<HTMLDivElement>(null)
  const expanded=open&&!disabled
  const close=()=>{setOpen(false);setQuery('')}
  const show=()=>{if(!disabled&&!open){setQuery('');setActive(Math.max(0,branches.indexOf(value)));setOpen(true)}}
  const choose=(branch:string)=>{onChange(branch);close()}
  useEffect(()=>{if(expanded)list.current?.children[active]?.scrollIntoView({block:'nearest'})},[active,expanded,query])
  return <div className="git-branch-select" onBlur={e=>{if(!e.currentTarget.contains(e.relatedTarget as Node|null))close()}}>
    <input id="git-import-branch" role="combobox" aria-label={t('Branch')} aria-autocomplete="list" aria-expanded={expanded} aria-controls="git-branch-options" aria-activedescendant={expanded&&options[active]?`git-branch-option-${active}`:undefined}
      autoComplete="off" disabled={disabled} value={expanded?query:value} placeholder={t('Search branches…')}
      onFocus={show} onClick={show} onChange={e=>{setQuery(e.target.value);setActive(0);setOpen(true)}}
      onKeyDown={e=>{
        if(e.nativeEvent.isComposing)return
        if(e.key==='ArrowDown'||e.key==='ArrowUp'){
          e.preventDefault()
          if(!expanded){show();return}
          if(options.length)setActive(i=>(i+(e.key==='ArrowDown'?1:-1)+options.length)%options.length)
        } else if(e.key==='Enter'&&expanded){
          e.preventDefault();if(options[active])choose(options[active])
        } else if(e.key==='Escape'&&expanded){e.preventDefault();e.stopPropagation();close()}
      }}/>
    <ChevronDown size={14} aria-hidden="true"/>
    {expanded&&<div ref={list} id="git-branch-options" role="listbox" aria-label={t('Branches')} className="git-branch-options">
      {options.map((branch,index)=><div key={branch} id={`git-branch-option-${index}`} role="option" aria-selected={branch===value} className={index===active?'active':''}
        onMouseDown={e=>e.preventDefault()} onMouseEnter={()=>setActive(index)} onClick={()=>choose(branch)}>
        <span>{branch}</span><small>{[branch===defaultBranch?t('Default'):'',imported.includes(branch)?t('Imported'):''].filter(Boolean).join(' · ')}</small>
      </div>)}
      {options.length===0&&<p role="status">{t('No branches match the filter.')}</p>}
    </div>}
  </div>
}
