import { useMemo, useState } from 'react'
import { Button } from '../components/Button'
import { Box, Folder, Info, Search } from '../icons'
import { api } from '../api'
import type { MemoryList, ProjectRow, RuleList, Team } from '../types'
import { useI18n } from '../i18n'
import { projectPath } from '../nav'
import { CreateBlockedModal, CreateManagedModal } from '../components/CreateProject'
import { Empty } from '../components/Empty'
import { WebhookRevealModal } from '../components/GitSyncModal'
import { IdleBranchesModal } from '../components/IdleBranchesModal'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { ProjectGuideModal } from '../components/ProjectGuideModal'
import { SourceBadge, StatusText } from '../components/ProjectMeta'
import { SourceSwitch, fromSource, type Source } from '../components/SourceSwitch'
import type { Resource } from '../hooks/useResource'
import { formatRecent, projectLabel } from '../lib/format'
import { idleBranches, idleSnoozed, snoozeIdle } from '../lib/idleBranches'
import { indexState } from '../lib/indexState'
import { isTodo, kept, memoriesOfProject } from '../lib/memories'
import { groupStatus, isManaged, rowApi, rowKey, withRows, type ProjectList } from '../lib/projects'
import { activeCount, projectOf, rulesOfProject } from '../lib/rules'

// ProjectsPage lists the projects of the user, or of the team whose space is
// open, one row per name; its branches are on the project's own page.
export function ProjectsPage({list,rules,memories,team,onNavigate}:{rules:RuleList|null;memories:MemoryList|null;list:Resource<ProjectList>&{data:ProjectList};team?:Team;onNavigate:(path:string)=>void}){
  const {t,language}=useI18n()
  const {rows,projects,createEnabled,canManage,gitPolicy}=list.data
  const [query,setQuery]=useState('')
  const [source,setSource]=useState<Source>('all')
  const filtered=useMemo(()=>{
    const q=query.trim().toLowerCase()
    return projects.filter(p=>p.rows.some(r=>fromSource(r,source))&&(!q||p.name.toLowerCase().includes(q)||p.rows.some(r=>r.branch?.toLowerCase().includes(q))))
  },[projects,query,source])
  const idle=useMemo(()=>idleBranches(rows),[rows])
  const [snoozed,setSnoozed]=useState(idleSnoozed)
  const [cleaning,setCleaning]=useState(false)
  const [creating,setCreating]=useState(false)
  const [createBlocked,setCreateBlocked]=useState(false)
  const [guideProject,setGuideProject]=useState<ProjectRow|null>(null)
  const [webhookReveal,setWebhookReveal]=useState<{id:string;title:string;secret:string}|null>(null)
  const removeIdle=async(p:ProjectRow)=>{
    await api(rowApi(p),{method:'DELETE'})
    list.setData(cur=>cur&&withRows(cur,cur.rows.filter(o=>rowKey(o)!==rowKey(p))))
  }
  const indexing=rows.some(p=>['uploading','indexing'].includes(indexState(p).kind))
  const mixed=rows.some(isManaged)&&rows.some(p=>!isManaged(p))
  return <>
    <PageHeader title={t('Projects')} actions={<>
      {mixed&&<SourceSwitch source={source} onChange={setSource}/>}
      {projects.length>0&&<label className="table-search compact"><Search size={13}/><input value={query} onChange={e=>setQuery(e.target.value)} placeholder={t('Filter by project name')} aria-label={t('Filter by project name')}/></label>}
      {canManage&&<Button auto scale={.7} type="secondary" onClick={()=>createEnabled?setCreating(true):setCreateBlocked(true)}>{t('Add project')}</Button>}</>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {indexing&&<div className="page-hint"><Info size={14}/><span>{t('The first retrieval of each project indexes it in the background; larger projects take longer, please be patient.')}</span></div>}
    {idle.length>0&&!snoozed&&<div className="idle-bar">
      <i className="status-dot warn"/>
      <p><strong>{t('Branches unused for more than 7 days: {n}.',{n:idle.length})}</strong>{language==='en'&&' '}{t('Other branches of the same projects are still in use.')}</p>
      <div><button type="button" className="text-link" onClick={()=>{snoozeIdle();setSnoozed(true)}}>{t('Don\'t remind me for 30 days')}</button>
      <Button auto scale={.7} onClick={()=>setCleaning(true)}>{t('Review and clean up')}</Button></div>
    </div>}
    {!projects.length?team?<Empty icon={Box} title={t('This team has no projects yet.')} text={t(canManage?'Create a cloud project here, or move one of yours into the team from its settings.':'The team’s administrators can add cloud projects.')}/>
      :<Empty icon={Box} title={t('No BCE projects yet.')} text={t('Run a search from your MCP client to index one, or create a cloud project.')}/>
    :!filtered.length?<Empty icon={Search} title={t('No projects match.')} text={t('Try a different keyword.')}/>
    :<div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Projects')}>
      <table className="data-table fixed-table card-table project-list">
        <thead><tr><th>{t('Name')}</th><th className="num">{t('Branches')}</th><th className="num wide-only">{t('Rules')}</th><th className="num wide-only">{t('Memories')}</th><th>{t('Status')}</th><th>{t('Last used')}</th></tr></thead>
        <tbody>{filtered.map(p=>{const cloud=p.rows.find(isManaged),failed=p.rows.find(r=>r.git?.status==='error'),known=memories&&memoriesOfProject(memories,projectOf(memories,p.name,p.rows));return <tr key={p.name} onClick={()=>onNavigate(projectPath(p.name))}>
          <td className="c-main"><span className="repo-title"><Folder size={16}/><a href={'#'+projectPath(p.name)} title={p.name} onClick={e=>{if(e.metaKey||e.ctrlKey||e.shiftKey){e.stopPropagation();return}e.preventDefault()}}>{p.name}</a>{cloud&&<SourceBadge project={cloud}/>}</span></td>
          <td className="num c-extra" data-label={t('Branches')}>{p.rows.length}</td>
          <td className="num wide-only">{rules?activeCount(rulesOfProject(rules,projectOf(rules,p.name,p.rows))):'—'}</td>
          <td className="num wide-only">{known?.some(isTodo)&&<i className="status-dot warn" title={t('Some need a look')}/>}{known?kept(known).length:'—'}</td>
          <td className="c-side"><StatusText status={groupStatus(p)} title={failed?.git?.last_error}/></td>
          <td className="c-meta">{formatRecent(p.rows[0].updated_at,language)}</td>
        </tr>})}</tbody>
      </table>
    </div>}
    {guideProject&&<ProjectGuideModal project={guideProject} onClose={()=>setGuideProject(null)}/>}
    {webhookReveal&&<WebhookRevealModal projectID={webhookReveal.id} projectTitle={webhookReveal.title} secret={webhookReveal.secret} onClose={()=>setWebhookReveal(null)}/>}
    {createBlocked&&<CreateBlockedModal onClose={()=>setCreateBlocked(false)}/>}
    {creating&&<CreateManagedModal team={team} gitPolicy={gitPolicy} onClose={()=>setCreating(false)} onDisabled={()=>{list.setData(cur=>cur&&{...cur,createEnabled:false});setCreating(false);setCreateBlocked(true)}} onCreated={p=>{setCreating(false);setQuery('');setSource('all');list.reload();if(p.webhook_secret)setWebhookReveal({id:p.id,title:projectLabel(p.name,p.branch),secret:p.webhook_secret});else if(!p.git)setGuideProject(p)}}/>}
    {cleaning&&<IdleBranchesModal branches={idle} rowKey={rowKey} remove={removeIdle} onClose={()=>{setCleaning(false);list.reload()}}/>}
  </>
}
