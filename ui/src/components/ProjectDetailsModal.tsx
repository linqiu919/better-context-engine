import { useEffect, useRef, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import type { AceProject, GitSources } from '../types'
import { useI18n } from '../i18n'
import { useResource } from '../hooks/useResource'
import { intervalLabel, projectKey, projectPath, syncActive, syncIntervals, syncLabel } from '../lib/projects'
import { bytes, formatDate, projectLabel } from '../lib/format'
import { LoadError } from './LoadError'
import { GitSyncHistory } from './GitSyncHistory'
import { ProjectAccess } from './ProjectAccess'

const detailTabs=[{id:'overview',label:'Overview'},{id:'settings',label:'Sync settings'},{id:'history',label:'Sync history'},{id:'access',label:'HTTP access'}] as const
type DetailTab=typeof detailTabs[number]['id']

export function ProjectDetailsModal({project:initial,refresh,onClose,onChanged}:{project:AceProject;refresh:number;onClose:()=>void;onChanged:()=>void}) {
  const {t,language}=useI18n()
  const git=initial.source==='git',repositoryId=initial.repository_id||''
  const key=projectKey(initial)
  const tabs=git?detailTabs:detailTabs.filter(item=>item.id==='overview'||item.id==='access')
  const project=useResource(async()=>{
    const result=await api<{projects:AceProject[]}>('/api/v1/me/ace-projects?include_git=true')
    const found=result.projects.find(p=>projectKey(p)===key)
    if(!found)throw new Error('Project not found.')
    return found
  },[key,refresh])
  const capability=useResource(()=>git?api<GitSources>('/api/v1/git-sources'):Promise.resolve(null),[git])
  const [busy,updateBusy]=useState(false),[error,setError]=useState(''),[notice,setNotice]=useState('')
  const busyRef=useRef(false)
  const setBusy=(value:boolean)=>{busyRef.current=value;updateBusy(value)}
  const [tab,setTab]=useState<DetailTab>('overview')
  const root=useRef<HTMLDivElement>(null)
  const p=project.data
  const active=syncActive(p?.sync?.status)
  const enabled=Boolean(capability.data?.enabled&&capability.data?.available)
  const reload=()=>{project.reload();onChanged()}
  useEffect(()=>{
    if(!active||project.loading)return
    const timer=window.setTimeout(project.reload,3000)
    return()=>window.clearTimeout(timer)
  },[active,project.loading,project.reload])
  useEffect(()=>{
    const previous=document.activeElement as HTMLElement|null
    root.current?.focus()
    return()=>previous?.focus()
  },[])
  useEffect(()=>{
    const onKey=(e:KeyboardEvent)=>{
      if(e.key==='Escape'&&!busyRef.current)onClose()
      if(e.key==='Tab'){
        const nodes=Array.from(root.current?.querySelectorAll<HTMLElement>('button:not(:disabled),input:not(:disabled),select:not(:disabled),a[href],summary')||[]).filter(node=>node.tabIndex>=0&&node.getClientRects().length>0)
        const first=nodes[0],last=nodes[nodes.length-1]
        if(e.shiftKey&&(document.activeElement===first||document.activeElement===root.current)){e.preventDefault();last?.focus()}
        else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus()}
      }
    }
    document.addEventListener('keydown',onKey)
    return()=>document.removeEventListener('keydown',onKey)
  },[onClose])
  const sync=async()=>{
    if(!p||busy||active||!enabled)return
    setBusy(true);setError('');setNotice('')
    try { await api(projectPath(p,'git-sync'),{method:'POST',...jsonBody({})});setNotice('Sync request accepted.');reload() }
    catch(e) { setError((e as Error).message) }
    finally { setBusy(false) }
  }
  const title=t(git?'Git project details':'Project details')
  const tabId=(id:DetailTab)=>`project-detail-${encodeURIComponent(key)}-${id}`
  const selectTab=(id:DetailTab)=>{
    setTab(id)
    document.getElementById(tabId(id))?.focus()
  }
  return <div className="modal-backdrop" onClick={()=>{if(!busy)onClose()}}>
      <div ref={root} className="modal-card git-project-modal" role="dialog" aria-modal="true" aria-label={title} tabIndex={-1} onClick={e=>e.stopPropagation()}>
        <div className="git-detail-head git-project-head"><div><h3>{p?projectLabel(p.name,p.branch):title}</h3><div className="git-detail-badges"><span className="worktree-badge project-source">{t(git?'Git managed':'MCP workspace')}</span>{git&&p&&<span className={`status-pill ${p.sync?.last_error_code||p.sync?.status==='failed'?'error':active?'warn':!p.snapshot_id?'warn':'ok'}`}>{t(syncLabel(p.sync?.status))}</span>}</div></div><Button auto scale={.75} disabled={busy} onClick={onClose}>{t('Close')}</Button></div>
        {project.error&&<LoadError error={project.error} onRetry={project.reload}/>}
        {!p&&!project.error&&<Loading/>}
        {p&&<>
          {git&&<p className="git-remote git-detail-remote">{p.remote_url}</p>}
          <div className="git-detail-tabs" role="tablist" aria-label={title}>
            {tabs.map((item,index)=><button key={item.id} id={tabId(item.id)} type="button" role="tab" aria-selected={tab===item.id} aria-controls={`${tabId(item.id)}-panel`} tabIndex={tab===item.id?0:-1} onClick={()=>setTab(item.id)} onKeyDown={e=>{
              const next=e.key==='ArrowRight'?(index+1)%tabs.length:e.key==='ArrowLeft'?(index+tabs.length-1)%tabs.length:e.key==='Home'?0:e.key==='End'?tabs.length-1:-1
              if(next>=0){e.preventDefault();selectTab(tabs[next].id)}
            }}>{t(item.label)}</button>)}
          </div>
          <div className="git-detail-body">
          {git&&!enabled&&<p className="git-banner">{t('Git sync is unavailable. Existing snapshots remain searchable.')}</p>}
          {capability.error&&<LoadError error={capability.error} onRetry={capability.reload}/>}
          {p.sync?.last_error_code&&<p className="form-error" role="alert">{t(p.sync.last_error_code)} · {t(p.snapshot_id?'The last published snapshot is still searchable.':'The first sync has not published a snapshot yet.')}</p>}
          {!p.snapshot_id&&!p.sync?.last_error_code&&<p className="git-banner">{t(git?'The first sync has not published a snapshot yet.':'The first upload has not published a snapshot yet.')}</p>}
          {error&&<p className="form-error" role="alert">{t(error)}</p>}
          {notice&&<p className="git-banner" role="status">{t(notice)}</p>}
          <section role="tabpanel" id={`${tabId('overview')}-panel`} aria-labelledby={tabId('overview')} hidden={tab!=='overview'} tabIndex={0}>
          {git&&<div className="git-detail-actions"><Button auto scale={.75} type="secondary" disabled={!enabled||Boolean(active)||busy} loading={busy} onClick={sync}>{t('Sync now')}</Button><Button auto scale={.75} disabled={busy} onClick={reload}>{t('Refresh')}</Button></div>}
          <dl className="git-stat-grid">
            <div><dt>{t('Files')}</dt><dd>{p.file_count}</dd></div>
            <div><dt>{t('Context chunks')}</dt><dd>{p.chunk_count}</dd></div>
            <div><dt>{t('Storage')}</dt><dd>{bytes(p.storage_bytes)}</dd></div>
          </dl>
          {git&&<dl className="git-facts">
            <div><dt>{t('Published commit')}</dt><dd title={p.commit}>{p.commit?.slice(0,12)||t('Not published')}</dd></div>
            <div><dt>{t('Automatic sync')}</dt><dd>{t(p.sync?.paused?'Auto sync paused':intervalLabel(p.sync?.interval_seconds||0))}</dd></div>
            <div><dt>{t('Last checked')}</dt><dd>{p.sync?.last_checked_at?formatDate(p.sync.last_checked_at,language):'—'}</dd></div>
            <div><dt>{t('Last published')}</dt><dd>{p.sync?.last_published_at?formatDate(p.sync.last_published_at,language):'—'}</dd></div>
          </dl>}
          </section>
          {git&&<><section role="tabpanel" id={`${tabId('settings')}-panel`} aria-labelledby={tabId('settings')} hidden={tab!=='settings'} tabIndex={0}>
            <GitSyncSettings key={repositoryId} project={p} busy={busy} setBusy={setBusy} onSaved={()=>{setNotice('Sync settings saved.');reload()}}/>
          </section>
          <section role="tabpanel" id={`${tabId('history')}-panel`} aria-labelledby={tabId('history')} hidden={tab!=='history'} tabIndex={0}>
            {tab==='history'&&<GitSyncHistory repositoryId={repositoryId} active={active}/>}
          </section></>}
          <section role="tabpanel" id={`${tabId('access')}-panel`} aria-labelledby={tabId('access')} hidden={tab!=='access'} tabIndex={0}>
            {tab==='access'&&<ProjectAccess project={p}/>}
          </section>
          </div>
        </>}
      </div>
    </div>
}

function GitSyncSettings({project,busy,setBusy,onSaved}:{project:AceProject;busy:boolean;setBusy:(busy:boolean)=>void;onSaved:()=>void}) {
  const {t}=useI18n()
  const [name,setName]=useState(project.name),[interval,setInterval]=useState(project.sync?.interval_seconds||0),[paused,setPaused]=useState(project.sync?.paused||false)
  const [error,setError]=useState('')
  const save=async(e:React.FormEvent)=>{
    e.preventDefault();if(busy)return
    setBusy(true);setError('')
    try { await api(projectPath(project,'git-sync'),{method:'PATCH',...jsonBody({name:name.trim(),interval_seconds:interval,paused})});onSaved() }
    catch(e) { setError((e as Error).message) }
    finally { setBusy(false) }
  }
  return <form className="git-form git-sync-form" onSubmit={save}><fieldset disabled={busy}>
    <label className="setting-field"><span>{t('Display name')}</span><input required value={name} onChange={e=>setName(e.target.value)}/></label>
    <label className="setting-field"><span>{t('Sync interval')}</span><select aria-label={t('Sync interval')} value={interval} onChange={e=>setInterval(Number(e.target.value))}>{syncIntervals.map(n=><option key={n} value={n}>{t(intervalLabel(n))}</option>)}</select></label>
    <label className="git-check"><input type="checkbox" checked={paused} onChange={e=>setPaused(e.target.checked)}/>{t('Pause automatic sync')}</label><p className="modal-hint">{t('Pausing automatic sync still allows manual sync and retrieval.')}</p>
    </fieldset>{error&&<p className="form-error" role="alert">{t(error)}</p>}<div className="settings-actions"><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={busy||!name.trim()}>{t('Save sync settings')}</Button></div>
  </form>
}
