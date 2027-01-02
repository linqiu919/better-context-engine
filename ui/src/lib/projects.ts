import { api } from '../api'
import type { BceProject, GitPolicy, ManagedProject, ProjectRow } from '../types'
import { projectStatus, type ProjectStatus } from './indexState'

// A project is every index of one name: its branches uploaded by MCP clients
// and the cloud projects of that name. Rows and groups are newest first.
export type Project={name:string;rows:ProjectRow[]}
// ProjectList is what one space holds: the user's own (space '') or a team's.
// canManage tells whether the user may change its projects.
export type ProjectList={space:string;canManage:boolean;rows:ProjectRow[];projects:Project[];createEnabled:boolean;gitPolicy?:GitPolicy}

export const isManaged=(p:ProjectRow)=>p.kind==='managed'
export const rowKey=(p:ProjectRow)=>isManaged(p)?'managed:'+p.id:(p.owner_id||'')+p.name+'\n'+(p.branch||'')
// MCP rows are keyed by (name, branch), branch riding along as a query
// param; managed rows by ID.
export const rowApi=(p:ProjectRow)=>isManaged(p)?`/api/v1/me/managed-projects/${encodeURIComponent(p.id||'')}`:`/api/v1/me/ace-projects/${encodeURIComponent(p.name)}${p.branch?`?branch=${encodeURIComponent(p.branch)}`:''}`

// DELETE_TEXT says what deleting a project takes away.
export const DELETE_TEXT={
  mcp:'All of its index data (snapshots, fragments, vectors) will be permanently erased and cannot be recovered; retrieval stops working until your client re-uploads the workspace on its next search.',
  push:'The project and its published index will be permanently erased; agents querying its project_id get "project not found" and pushes to it fail.',
  git:'The project, its remote Git sync settings/credentials and published index will be permanently erased; agents querying its project_id get "project not found".',
}
export const deleteKind=(p:ProjectRow):keyof typeof DELETE_TEXT=>p.git?'git':isManaged(p)?'push':'mcp'
// adminApi is the row for administrators, whoever it belongs to.
export const adminApi=(p:ProjectRow)=>isManaged(p)?`/api/v1/admin/managed-projects/${encodeURIComponent(p.id||'')}`:`/api/v1/admin/users/${encodeURIComponent(p.owner_id||'')}/ace-projects/${encodeURIComponent(p.name)}${p.branch?`?branch=${encodeURIComponent(p.branch)}`:''}`

export function groupProjects(rows:ProjectRow[]):Project[]{
  const groups=new Map<string,ProjectRow[]>()
  for(const row of rows)groups.set(row.name,[...groups.get(row.name)||[],row])
  return [...groups].map(([name,rows])=>({name,rows}))
}
export const withRows=(list:ProjectList,rows:ProjectRow[]):ProjectList=>({...list,rows,projects:groupProjects(rows)})

export async function loadProjects(space:string):Promise<ProjectList>{
  const [mcp,managed]=await Promise.all([
    space?{projects:[]}:api<{projects:BceProject[]}>('/api/v1/me/ace-projects'),
    api<{projects:ManagedProject[];create_enabled?:boolean;can_manage?:boolean;git_policy?:GitPolicy}>(`/api/v1/me/managed-projects${space&&`?team=${encodeURIComponent(space)}`}`),
  ])
  const rows=([...mcp.projects,...managed.projects] as ProjectRow[]).sort((a,b)=>Date.parse(b.updated_at)-Date.parse(a.updated_at))
  return {space,canManage:!space||managed.can_manage===true,rows,projects:groupProjects(rows),createEnabled:managed.create_enabled===true,gitPolicy:managed.git_policy}
}

// groupStatus is a failed sync if there is one, else what the index used last
// says.
export function groupStatus(p:Project):ProjectStatus|null{
  const all=p.rows.map(projectStatus)
  return all.find(s=>s?.tone==='bad')||all[0]
}
