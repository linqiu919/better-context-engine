import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { api } from '../api'
import { useResource } from '../hooks/useResource'
import { useI18n } from '../i18n'
import { formatDate } from '../lib/format'
import { syncLabel } from '../lib/projects'
import type { SyncJob } from '../types'
import { LoadError } from './LoadError'

export function GitSyncHistory({repositoryId,active}:{repositoryId:string;active:boolean}) {
  const {t}=useI18n()
  const [cursors,setCursors]=useState<string[]>([''])
  const cursor=cursors[cursors.length-1]
  const jobs=useResource(async()=>{
    const data=await api<{jobs:SyncJob[];next_cursor:string}>(`/api/v1/repositories/${encodeURIComponent(repositoryId)}/sync-jobs?limit=20${cursor?`&cursor=${encodeURIComponent(cursor)}`:''}`)
    return {...data,cursor}
  },[repositoryId,cursor,cursor?'history':active])
  const current=jobs.data?.cursor===cursor?jobs.data:null
  useEffect(()=>{
    if(!active||cursor||jobs.loading)return
    const timer=window.setTimeout(jobs.reload,3000)
    return()=>window.clearTimeout(timer)
  },[active,cursor,jobs.loading,jobs.reload])
  const latest=()=>{if(cursor)setCursors(['']);else jobs.reload()}
  return <>
    <div className="git-detail-head"><p className="settings-intro">{t('Newest first · 20 records per page')}</p><Button auto scale={.7} loading={jobs.loading} onClick={latest}>{t(cursor?'Back to latest':'Refresh')}</Button></div>
    {jobs.error&&<LoadError error={jobs.error} onRetry={jobs.reload}/>}
    {!current&&!jobs.error&&<Loading/>}
    <div className="git-job-list" aria-live="polite">
      {current?.jobs.length===0&&<p className="settings-intro">{t('No sync jobs yet.')}</p>}
      {current?.jobs.map(job=><SyncJobRow key={job.id} job={job}/>)}
    </div>
    <div className="git-history-pagination" aria-label={t('Sync history pages')}>
      <Button auto scale={.7} disabled={cursors.length===1||jobs.loading} onClick={()=>setCursors(cs=>cs.slice(0,-1))}>{t('Previous')}</Button>
      <span>{t('History page {page}',{page:cursors.length})}</span>
      <Button auto scale={.7} disabled={!current?.next_cursor||jobs.loading||Boolean(jobs.error)} onClick={()=>setCursors(cs=>[...cs,current!.next_cursor])}>{t('Next')}</Button>
    </div>
  </>
}

function SyncJobRow({job}:{job:SyncJob}) {
  const {t,language}=useI18n()
  const [expanded,setExpanded]=useState(false)
  const metadata=job.git_metadata
  return <div className="git-job">
    <div><strong>{t(syncLabel(job.status))}</strong><span>{[metadata?.trigger,metadata?.outcome].filter(Boolean).map(v=>t(v!)).join(' · ')}</span></div>
    <small>{formatDate(job.created_at,language)}</small>
    {job.error&&<><button className="git-job-error-toggle" type="button" aria-expanded={expanded} onClick={()=>setExpanded(v=>!v)}>{t(expanded?'Hide error':'View error')}</button>{expanded&&<p className="form-error">{t(job.error)}</p>}</>}
  </div>
}
