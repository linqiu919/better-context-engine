import { useMemo, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { BookOpen, Clock, Folder, RefreshCw, Settings, Trash2 } from '../icons'
import { api, jsonBody } from '../api'
import type { MemoryList, Overview, ProjectRow, RuleList, Team } from '../types'
import { useI18n } from '../i18n'
import { importPath, isManager, projectPath, type ProjectTab } from '../nav'
import { ConfirmModal } from '../components/ConfirmModal'
import { Empty } from '../components/Empty'
import { GitSyncModal, WebhookRevealModal } from '../components/GitSyncModal'
import { LoadError } from '../components/LoadError'
import { MemoryBoard } from '../components/MemoryBoard'
import { MemoryActions } from '../components/OrganizeMemories'
import { MoveProject } from '../components/MoveProject'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { ProjectFilesDrawer } from '../components/ProjectFilesDrawer'
import { ProjectGuideModal } from '../components/ProjectGuideModal'
import { BranchMeta, RowStatus, SourceBadge, StatusText } from '../components/ProjectMeta'
import { RowActions, type RowAction } from '../components/RowMenu'
import { RulesBoard } from '../components/RulesBoard'
import { SettingRow, Toggle } from '../components/SettingRow'
import { Tabs } from '../components/Tabs'
import { useMemoryBoard } from '../hooks/useMemoryBoard'
import { useLeaving } from '../hooks/useLeaving'
import { useResource, waiting, type Resource } from '../hooks/useResource'
import { bytes, formatRecent, projectLabel } from '../lib/format'
import { idleBranches } from '../lib/idleBranches'
import { isTodo, kept, memoriesOfProject } from '../lib/memories'
import { groupStatus, isManaged, rowApi, rowKey, withRows, type ProjectList } from '../lib/projects'
import { activeCount, projectOf, rulesOfProject } from '../lib/rules'
import { SearchPanel } from './SearchPanel'

const DELETE_TEXT={
  mcp:'All of its index data (snapshots, fragments, vectors) will be permanently erased and cannot be recovered; retrieval stops working until your client re-uploads the workspace on its next search.',
  push:'The project and its published index will be permanently erased; agents querying its project_id get "project not found" and pushes to it fail.',
  git:'The project, its remote Git sync settings/credentials and published index will be permanently erased; agents querying its project_id get "project not found".',
}

// ProjectPage is one project: its indexed branches, a retrieval test and its
// settings. team is the one whose space is open, teams are all of the user's.
export function ProjectPage({name,tab:asked,list,rules:ruleList,memories:memoryList,teams,team,refresh,onNavigate}:{name:string;tab:ProjectTab;list:Resource<ProjectList>&{data:ProjectList};rules:Resource<RuleList>;memories:Resource<MemoryList>;teams:Team[];team?:Team;refresh:number;onNavigate:(path:string)=>void}){
  const {t,language}=useI18n()
  const {canManage}=list.data,tab=asked==='settings'&&!canManage?'':asked
  const project=list.data.projects.find(p=>p.name===name)
  const idleDays=useMemo(()=>new Map(idleBranches(list.data.rows).map(b=>[b.project,b.days])),[list.data])
  const overview=useResource(()=>team?Promise.resolve(null):api<Overview>('/api/v1/overview?scope=me'),[refresh,team?.id])
  const [writing,setWriting]=useState(false),board=useMemoryBoard(memoryList)
  const ruleProject=useMemo(()=>project&&ruleList.data?projectOf(ruleList.data,name,project.rows):undefined,[project,ruleList.data,name])
  const rules=useMemo(()=>ruleList.data?rulesOfProject(ruleList.data,ruleProject):[],[ruleList.data,ruleProject])
  const memoryProject=useMemo(()=>project&&memoryList.data?projectOf(memoryList.data,name,project.rows):undefined,[project,memoryList.data,name])
  const memories=useMemo(()=>memoryList.data?memoriesOfProject(memoryList.data,memoryProject):[],[memoryList.data,memoryProject])
  const table=useLeaving<HTMLTableSectionElement>()
  const [files,setFiles]=useState<ProjectRow|null>(null)
  const [guide,setGuide]=useState<ProjectRow|null>(null)
  const [gitModal,setGitModal]=useState<{project:ProjectRow;tab:'settings'|'history'}|null>(null)
  const [webhook,setWebhook]=useState<{id:string;title:string;secret:string}|null>(null)
  const [busy,setBusy]=useState('')
  const [error,setError]=useState('')
  // One index, or the whole project.
  const [pendingDelete,setPendingDelete]=useState<ProjectRow[]|null>(null)
  const [deleting,setDeleting]=useState(false)
  const [deleteError,setDeleteError]=useState('')
  if(!project)return <><PageHeader title={name}/><Empty title={t('This project no longer exists.')} text={t('It may have been deleted or renamed.')}/>
    <div className="center-action"><Button auto scale={.7} onClick={()=>onNavigate('projects')}>{t('All projects')}</Button></div></>
  const {rows}=project,cloud=rows.find(isManaged),targets=teams.filter(isManager)
  const change=(update:(rows:ProjectRow[])=>ProjectRow[])=>list.setData(cur=>cur&&withRows(cur,update(cur.rows)))
  const act=async(row:ProjectRow,run:()=>Promise<void>)=>{
    if(busy)return
    setBusy(rowKey(row));setError('')
    try{await run()}catch(e){setError(t((e as Error).message))}finally{setBusy('')}
  }
  const sync=(p:ProjectRow)=>act(p,async()=>{await api(`${rowApi(p)}/sync`,{method:'POST'});list.reload()})
  // Protection only stops agents. Branches they never delete need no switch.
  const protect=(p:ProjectRow,on:boolean)=>act(p,async()=>{
    await api(`/api/v1/me/ace-projects/${encodeURIComponent(p.name)}/protection${p.branch?`?branch=${encodeURIComponent(p.branch)}`:''}`,{method:'PUT',...jsonBody({protected:on})})
    change(all=>all.map(o=>rowKey(o)===rowKey(p)?{...o,protected:on}:o))
  })
  const confirmDelete=async()=>{
    if(!pendingDelete||deleting)return
    setDeleting(true);setDeleteError('')
    const gone=new Set<string>()
    try{
      for(const p of pendingDelete){await api(rowApi(p),{method:'DELETE'});gone.add(rowKey(p))}
      setPendingDelete(null)
      if(gone.size===rows.length){onNavigate('projects');change(all=>all.filter(p=>!gone.has(rowKey(p))))}
      else table.leave([...gone][0],()=>change(all=>all.filter(p=>!gone.has(rowKey(p)))))
    }catch(e){setDeleteError(t((e as Error).message));change(all=>all.filter(p=>!gone.has(rowKey(p))));setPendingDelete(rest=>rest&&rest.filter(p=>!gone.has(rowKey(p))))}
    finally{setDeleting(false)}
  }
  const remove=(targets:ProjectRow[])=>{setDeleteError('');setPendingDelete(targets)}
  const actions=(p:ProjectRow)=>{
    const git=isManaged(p)&&p.git,items:RowAction[]=[]
    if(git&&canManage)items.push({label:t('Sync'),icon:<RefreshCw/>,loading:busy===rowKey(p),disabled:git.status==='syncing'||git.status==='queued'||!!busy,onAction:()=>void sync(p)})
    items.push({label:t('Files'),icon:<Folder/>,disabled:!p.snapshot_id,onAction:()=>setFiles(p)})
    if(git)items.push({label:t('Sync history'),icon:<Clock/>,onAction:()=>setGitModal({project:p,tab:'history'})})
    if(isManaged(p)&&rows.filter(isManaged).length>1)items.push({label:t('Connect'),icon:<BookOpen/>,onAction:()=>setGuide(p)})
    if(canManage)items.push({label:t('Delete'),icon:<Trash2/>,danger:true,disabled:table.leaving===rowKey(p),onAction:()=>remove([p])})
    return <RowActions items={items}/>
  }
  const label=(p:ProjectRow)=>p.branch||t('Default'),status=groupStatus(project)
  const searches=overview.data?.project_searches?.find(p=>p.name===name)?.count||0
  return <>
    <PageHeader title={name} status={status&&<StatusText status={status}/>}
      actions={tab==='rules'?<><Button auto scale={.7} onClick={()=>onNavigate(importPath(ruleProject?.id))}>{t('Import')}</Button><Button auto scale={.7} type="secondary" onClick={()=>setWriting(true)}>{t('New rule')}</Button></>
        :tab==='memory'?<MemoryActions list={memoryList.data} memories={memories} board={board} disabled={!memoryProject}/>
        :<Button auto scale={.7} onClick={()=>cloud?setGuide(cloud):window.open('#mcp','_blank','noopener')}>{t('How to connect')}</Button>}
      tabs={<Tabs value={tab} label={name} onChange={next=>onNavigate(projectPath(name,next))} items={[{key:'',label:t('Code')},{key:'search',label:t('Retrieval test')},{key:'rules',label:`${t('Rules')} ${activeCount(rules)}`},{key:'memory',label:`${t('Memories')} ${kept(memories).length}`,note:memories.some(isTodo)?t('Some need a look'):undefined},...canManage?[{key:'settings' as const,label:t('Settings')}]:[]]}/>}/>
    {error&&<p className="form-error">{error}</p>}
    {tab==='search'?<SearchPanel key={name} projects={rows}/>
    :tab==='rules'?ruleList.data?<RulesBoard key={name} list={ruleList.data} rules={rules} project={ruleProject} teamID={team?.id} creating={writing} onCreating={setWriting} onChanged={ruleList.reload}/>:<LoadError error={ruleList.error} onRetry={ruleList.reload}/>
    :tab==='memory'?memoryList.data?<MemoryBoard key={name} list={memoryList.data} memories={memories} project={memoryProject} teamID={team?.id} board={board} onChanged={memoryList.reload} onRules={ruleList.reload} onNavigate={onNavigate}/>:<LoadError error={memoryList.error} onRetry={memoryList.reload}/>
    :tab==='settings'?<>
      <Panel title={t('Protection')} sub={rows.some(p=>!isManaged(p))?t('Protected branches cannot be deleted by agents. You can still delete them here.'):undefined} flush>
        {rows.filter(p=>!isManaged(p)).map(p=><SettingRow key={rowKey(p)} inline label={label(p)} hint={p.branch_protected?t('Protected by default'):undefined}>
          <Toggle label={t('Protect {name}',{name:label(p)})} checked={!!p.protected||!!p.branch_protected} disabled={!!p.branch_protected||!!busy} onChange={on=>void protect(p,on)}/></SettingRow>)}
        {!rows.some(p=>!isManaged(p))&&<p className="panel-note">{t('Agents cannot delete cloud projects.')}</p>}
      </Panel>
      {rows.some(p=>p.git)&&<Panel title={t('Remote Git')} flush>
        {rows.filter(p=>p.git).map(p=><SettingRow key={rowKey(p)} inline label={label(p)} hint={p.git!.last_error||p.git!.remote_url}><Button auto scale={.7} icon={<Settings/>} onClick={()=>setGitModal({project:p,tab:'settings'})}>{t('Sync settings')}</Button></SettingRow>)}
      </Panel>}
      {cloud&&(team||targets.length>0)&&<MoveProject name={name} rows={rows.filter(isManaged)} team={team} targets={targets} onMoved={()=>{onNavigate('projects');list.reload()}}/>}
      <Panel title={t('Delete project')} flush>
        <SettingRow inline label={t('Erases every branch of this project: {n} in total.',{n:rows.length})}><Button auto scale={.7} type="error" ghost onClick={()=>remove(rows)}>{t('Delete')}</Button></SettingRow>
      </Panel>
    </>:waiting(overview)?<Loading/>:<>
      <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Code')}>
        <table className="data-table fixed-table card-table branch-table">
          <thead><tr><th>{t('Branch')}</th><th className="num">{t('Files')}</th><th className="num wide-only">{t('Storage')}</th><th>{t('Last used')}</th><th>{t('Status')}</th><th/></tr></thead>
          <tbody ref={table.ref}>{rows.map(p=><tr key={rowKey(p)} data-key={rowKey(p)} className={table.leaving===rowKey(p)?'row-leaving':undefined}>
            <td className="c-main"><span className="repo-title"><strong title={label(p)}>{label(p)}</strong><SourceBadge project={p}/></span><BranchMeta project={p}/></td>
            <td className="num c-extra" data-label={t('Files')}>{p.file_count.toLocaleString('en')}</td>
            <td className="num wide-only">{bytes(p.storage_bytes)}</td>
            <td className="c-meta">{formatRecent(p.updated_at,language)}</td>
            <td className="c-side">{idleDays.has(p)?<span className="state"><i className="status-dot"/>{t('Unused for {n} days, can be cleaned up',{n:idleDays.get(p)!})}</span>:<RowStatus project={p}/>}</td>
            <td className="c-act">{actions(p)}</td>
          </tr>)}</tbody>
        </table>
      </div>
      {team?null:overview.data?<dl className="project-week"><dt>{t('Searches, last 7 days')}</dt><dd>{searches.toLocaleString('en')}</dd></dl>:<LoadError error={overview.error} onRetry={overview.reload}/>}
    </>}
    {files&&<ProjectFilesDrawer project={files.name} branch={files.branch} path={isManaged(files)?`${rowApi(files)}/files`:undefined} onClose={()=>setFiles(null)}/>}
    {guide&&<ProjectGuideModal project={guide} onClose={()=>setGuide(null)}/>}
    {gitModal&&<GitSyncModal key={`${gitModal.project.id}:${gitModal.tab}`} project={gitModal.project} policy={list.data.gitPolicy} readOnly={!canManage} initialTab={gitModal.tab} refresh={refresh} onClose={()=>setGitModal(null)} onSaved={updated=>{setGitModal(null);list.reload();if(updated.webhook_secret)setWebhook({id:updated.id,title:projectLabel(updated.name,updated.branch),secret:updated.webhook_secret})}}/>}
    {webhook&&<WebhookRevealModal projectID={webhook.id} projectTitle={webhook.title} secret={webhook.secret} onClose={()=>setWebhook(null)}/>}
    {pendingDelete&&pendingDelete.length>0&&<ConfirmModal
      title={t('Delete project')} target={pendingDelete.map(p=>projectLabel(p.name,p.branch)).join(language==='zh'?'、':', ')}
      text={[...new Set(pendingDelete.map(p=>p.git?'git':isManaged(p)?'push':'mcp'))].map(kind=>t(DELETE_TEXT[kind as keyof typeof DELETE_TEXT])).join(' ')}
      confirmLabel={t('Delete')} danger busy={deleting} error={deleteError}
      onCancel={()=>{if(!deleting)setPendingDelete(null)}} onConfirm={()=>void confirmDelete()}/>}
  </>
}
