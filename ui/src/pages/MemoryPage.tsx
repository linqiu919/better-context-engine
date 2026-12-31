import { useMemo, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Search } from '../icons'
import type { MemoryList, Team } from '../types'
import { useI18n } from '../i18n'
import { LoadError } from '../components/LoadError'
import { MemoryBoard } from '../components/MemoryBoard'
import { MemoryActions } from '../components/OrganizeMemories'
import { PageHeader } from '../components/PageHeader'
import { useMemoryBoard } from '../hooks/useMemoryBoard'
import type { Resource } from '../hooks/useResource'
import { inSpace } from '../lib/memories'

// MemoryPage holds what is known about the projects of the open space.
export function MemoryPage({memories,team,onRules,onNavigate}:{memories:Resource<MemoryList>;team?:Team;onRules:()=>void;onNavigate:(path:string)=>void}){
  const {t}=useI18n()
  const board=useMemoryBoard(memories)
  const [query,setQuery]=useState('')
  const list=memories.data
  const shown=useMemo(()=>list?list.memories.filter(m=>inSpace(m,list,team?.id)):[],[list,team?.id])
  return <>
    <PageHeader title={t('Memories')} actions={<>
      {shown.length>0&&board.shown!=='tidy'&&<label className="table-search compact"><Search size={13}/><input value={query} onChange={e=>setQuery(e.target.value)} placeholder={t('Search memories')} aria-label={t('Search memories')}/></label>}
      <MemoryActions list={list} memories={shown} board={board} disabled={!list?.projects.length}/></>}/>
    {list?<MemoryBoard list={list} memories={shown} teamID={team?.id} query={query} board={board} onChanged={memories.reload} onRules={onRules} onNavigate={onNavigate}/>
    :memories.error?<LoadError error={memories.error} onRetry={memories.reload}/>:<Loading/>}
  </>
}
