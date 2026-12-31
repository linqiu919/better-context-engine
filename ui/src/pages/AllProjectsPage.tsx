import { useMemo, useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Search } from '../icons'
import { api } from '../api'
import type { BceProject, ManagedProject, ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { Empty } from '../components/Empty'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { Pagination } from '../components/Pagination'
import { BranchMeta, SourceBadge } from '../components/ProjectMeta'
import { SourceSwitch, fromSource, type Source } from '../components/SourceSwitch'
import { useFitRows } from '../hooks/useFitRows'
import { usePaged } from '../hooks/usePaged'
import { useResource } from '../hooks/useResource'
import { bytes, compact, formatDate } from '../lib/format'
import { rowKey } from '../lib/projects'

// AllProjectsPage lists every index of every user, for administrators.
export function AllProjectsPage({refresh}:{refresh:number}){
  const {t,language}=useI18n()
  const list=useResource(()=>Promise.all([
    api<{projects:BceProject[]}>('/api/v1/admin/ace-projects'),api<{projects:ManagedProject[]}>('/api/v1/admin/managed-projects'),
  ]).then(([mcp,managed])=>([...mcp.projects,...managed.projects] as ProjectRow[]).sort((a,b)=>Date.parse(b.updated_at)-Date.parse(a.updated_at))),[refresh])
  const [query,setQuery]=useState('')
  const [source,setSource]=useState<Source>('all')
  const filtered=useMemo(()=>{
    const q=query.trim().toLowerCase()
    return (list.data||[]).filter(p=>fromSource(p,source)&&(!q||[p.name,p.branch,p.owner_username].some(v=>v?.toLowerCase().includes(q))))
  },[list.data,query,source])
  const body=useRef<HTMLTableSectionElement>(null)
  const fit=useFitRows(body,filtered.length)
  const {page,setPage,paged,total,size}=usePaged(filtered,fit)
  if(!list.data)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  return <>
    <PageHeader title={t('All projects')} actions={<><SourceSwitch source={source} onChange={v=>{setSource(v);setPage(1)}}/>
      <label className="table-search compact"><Search size={13}/><input value={query} onChange={e=>{setQuery(e.target.value);setPage(1)}} placeholder={t('Filter by project or owner')} aria-label={t('Filter by project or owner')}/></label></>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('All projects')}>
      <table className="data-table fixed-table card-table projects-table all">
        <thead><tr><th>{t('Project')}</th><th>{t('Owner')}</th><th className="num">{t('Files')}</th><th className="num wide-only">{t('Context chunks')}</th><th className="num">{t('Vector coverage')}</th><th className="num wide-only">{t('Storage')}</th><th className="num">{t('Last active')}</th></tr></thead>
        <tbody ref={body}>{paged.map(p=><tr key={rowKey(p)}>
          <td className="c-main"><div className="repo-name"><div><span className="repo-title"><strong title={p.name}>{p.name}</strong><SourceBadge project={p}/></span><BranchMeta project={p} branch/></div></div></td>
          <td className="c-meta" title={p.owner_username}>{p.owner_username}</td>
          <td className="num">{compact(p.file_count)}</td>
          <td className="num wide-only">{compact(p.chunk_count)}</td>
          <td className="num c-side">{p.chunk_count?`${Math.floor(p.embedded_count/p.chunk_count*100)}%`:'—'}</td>
          <td className="num wide-only">{bytes(p.storage_bytes)}</td>
          <td className="c-act">{formatDate(p.updated_at,language)}</td>
        </tr>)}</tbody>
      </table>
      {!list.data.length?<Empty title={t('No BCE projects yet.')} text={t('Users have not indexed any projects yet.')}/>
      :!filtered.length&&<Empty title={t('No projects match.')} text={t('Try a different keyword.')}/>}
    </div>
    <Pagination total={total} page={page} onChange={setPage} size={size}/>
  </>
}
