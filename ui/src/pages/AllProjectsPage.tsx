import { useMemo, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Box, Folder, Search } from '../icons'
import { api } from '../api'
import type { BceProject, ManagedProject, ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { AdminProject } from '../components/AdminProject'
import { ConfirmModal } from '../components/ConfirmModal'
import { Empty } from '../components/Empty'
import { GitSyncModal } from '../components/GitSyncModal'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { Pagination } from '../components/Pagination'
import { BranchMeta, SourceBadge } from '../components/ProjectMeta'
import { SourceSwitch, fromSource, type Source } from '../components/SourceSwitch'
import { toast } from '../components/Toasts'
import { useFitRows } from '../hooks/useFitRows'
import { useLeaving } from '../hooks/useLeaving'
import { usePaged } from '../hooks/usePaged'
import { useResource } from '../hooks/useResource'
import { bytes, compact, formatRecent, projectLabel } from '../lib/format'
import { DELETE_TEXT, adminApi, deleteKind, isManaged, rowKey } from '../lib/projects'

// AllProjectsPage lists every index of every user, for administrators. A row
// opens its details, where it can be synced or deleted.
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
  const {ref:body,leaving,leave}=useLeaving<HTMLTableSectionElement>()
  const [viewing,setViewing]=useState(''),[history,setHistory]=useState<ProjectRow|null>(null),[pending,setPending]=useState<ProjectRow|null>(null),[busy,setBusy]=useState(false)
  const fit=useFitRows(body,filtered.length)
  const {page,setPage,paged,total,size}=usePaged(filtered,fit)
  if(!list.data)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  const shown=list.data.find(p=>rowKey(p)===viewing)
  const act=async(run:()=>Promise<void>)=>{
    if(busy)return
    setBusy(true)
    try{await run()}catch(e){toast.error(e)}finally{setBusy(false)}
  }
  const sync=(p:ProjectRow)=>act(async()=>{await api(`${adminApi(p)}/sync`,{method:'POST'});list.reload();toast.ok('Sync started')})
  const remove=(p:ProjectRow)=>act(async()=>{
    await api(adminApi(p),{method:'DELETE'})
    const key=rowKey(p)
    setPending(null);setViewing('');toast.ok('Deleted')
    leave(key,()=>list.setData(cur=>cur&&cur.filter(o=>rowKey(o)!==key)))
  })
  return <>
    <PageHeader title={t('All projects')} actions={<><SourceSwitch source={source} onChange={v=>{setSource(v);setPage(1)}}/>
      <label className="table-search compact"><Search size={13}/><input value={query} onChange={e=>{setQuery(e.target.value);setPage(1)}} placeholder={t('Filter by project or owner')} aria-label={t('Filter by project or owner')}/></label></>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('All projects')}>
      <table className="data-table fixed-table card-table projects-table all">
        <thead><tr><th>{t('Project')}</th><th>{t('Owner')}</th><th className="num">{t('Files')}</th><th className="num wide-only">{t('Context chunks')}</th><th className="num">{t('Vector coverage')}</th><th className="num wide-only">{t('Storage')}</th><th className="num">{t('Last active')}</th></tr></thead>
        <tbody ref={body}>{paged.map(p=><tr key={rowKey(p)} data-key={rowKey(p)} className={leaving===rowKey(p)?'row-leaving':undefined} onClick={()=>setViewing(rowKey(p))}>
          <td className="c-main"><span className="repo-title"><Folder size={16}/><button type="button" className="row-open" title={p.name}>{p.name}</button><SourceBadge project={p}/><BranchMeta project={p} branch/></span></td>
          <td className="c-meta" title={p.owner_username}>{p.owner_username}</td>
          <td className="num">{compact(p.file_count)}</td>
          <td className="num wide-only">{compact(p.chunk_count)}</td>
          <td className="num c-side">{p.chunk_count?`${Math.floor(p.embedded_count/p.chunk_count*100)}%`:'—'}</td>
          <td className="num wide-only">{bytes(p.storage_bytes)}</td>
          <td className="c-act">{formatRecent(p.updated_at,language)}</td>
        </tr>)}</tbody>
      </table>
      {!list.data.length?<Empty icon={Box} title={t('No BCE projects yet.')} text={t('Users have not indexed any projects yet.')}/>
      :!filtered.length&&<Empty icon={Search} title={t('No projects match.')} text={t('Try a different keyword.')}/>}
    </div>
    <Pagination total={total} page={page} onChange={setPage} size={size}/>
    {shown&&<AdminProject key={rowKey(shown)} project={shown} all={list.data} refresh={refresh} busy={busy} onClose={()=>setViewing('')} onSync={()=>void sync(shown)} onHistory={()=>setHistory(shown)} onDelete={()=>setPending(shown)}/>}
    {history&&<GitSyncModal project={history} readOnly initialTab="history" refresh={refresh} onClose={()=>setHistory(null)} onSaved={()=>setHistory(null)}/>}
    {pending&&<ConfirmModal title={t('Delete project')} target={`${projectLabel(pending.name,pending.branch)} · ${pending.owner_username}`}
      text={`${t(isManaged(pending)?DELETE_TEXT[deleteKind(pending)]:"All of its index data (snapshots, fragments, vectors) will be permanently erased and cannot be recovered. The owner's client uploads the project again on its next search.")}${language==='zh'?'':' '}${t('The owner is not notified.')}`}
      confirmLabel={t('Delete')} danger busy={busy} onCancel={()=>setPending(null)} onConfirm={()=>void remove(pending)}/>}
  </>
}
