import { GitBranch, Shield } from '../icons'
import type { ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { isManaged } from '../lib/projects'
import { projectStatus, type ProjectStatus } from '../lib/indexState'

// SourceBadge marks a cloud project and how its code gets there.
export function SourceBadge({project:p}:{project:ProjectRow}){
  const {t}=useI18n()
  if(!isManaged(p))return null
  return p.git?<span className="source-badge git" title={t('Remote Git')}>Git</span>:<span className="source-badge" title={t('Push sync')}>Push</span>
}

// BranchMeta is what there is to say about one index besides its name.
export function BranchMeta({project:p,idleDays,branch}:{project:ProjectRow;idleDays?:number;branch?:boolean}){
  const {t}=useI18n()
  if(!(branch&&p.branch||p.worktree||p.commit||p.protected||p.branch_protected&&p.branch||idleDays))return null
  return <small className="repo-meta">
    {branch&&p.branch&&<><GitBranch size={10}/><span title={p.branch}>{p.branch}</span></>}
    {p.worktree&&<span className="worktree-badge" title={t('Linked git worktree')}>worktree</span>}
    {(p.protected||p.branch_protected&&p.branch)&&<span className="protected-tag" title={t(p.protected?'You protected this project; agents cannot delete it.':'This branch is protected by default; agents cannot delete it.')}><Shield size={10}/>{t('Protected')}</span>}
    {idleDays!==undefined&&<span className="idle-tag">{t('{n}d unused',{n:idleDays})}</span>}
    {p.commit&&<code className="commit-sha" title={p.commit}>{p.commit.slice(0,7)}</code>}
  </small>
}

export function StatusText({status:s,title}:{status:ProjectStatus|null;title?:string}){
  const {t}=useI18n()
  return s?<span className="state" title={title}><i className={`status-dot ${s.tone}`}/>{t(s.label)}{s.pct!==undefined&&` ${s.pct}%`}</span>:<>—</>
}
export const RowStatus=({project:p}:{project:ProjectRow})=><StatusText status={projectStatus(p)} title={p.git?.last_error}/>
