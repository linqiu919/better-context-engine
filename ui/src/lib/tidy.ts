import type { CodeCheck, MemoryContent, MemoryList, MemoryReview, MemorySuggestion, ProjectMemory, RuleProject, SuggestionAction } from '../types'

type T=(key:string,values?:Record<string,string|number>)=>string

// What a suggestion is called, its button and what it is called afterwards.
export const ACTIONS:Record<SuggestionAction,[string,string,string]>={
  merge:['Merge {n}','Merge','Merged'],rewrite:['Rewrite','Rewrite','Rewritten'],split:['Split into {n}','Split','Split up'],archive:['Archive','Archive','Archived'],
  conflict:['Contradiction','Keep this one','Kept one'],rule:['Make it a rule','Make it a rule','Made a rule'],share:['Share with the team','Share','Shared'],
}
export const actionName=(s:MemorySuggestion,t:T)=>t(ACTIONS[s.action][0],{n:s.action==='split'?s.results?.length||0:s.memories.length})
export const reasonOf=(s:MemorySuggestion,t:T)=>s.cause==='unused'?t('No agent got it and nobody confirmed it for 60 days.'):s.reason||''

// TidyScope is what one run is about: what the user keeps about a project or
// what its team knows. last is the latest run over it.
export type TidyScope={project:RuleProject;team:boolean;memories:ProjectMemory[];last?:MemoryReview}
export function tidyScopes(list:MemoryList,memories:ProjectMemory[]):TidyScope[]{
  const scopes=new Map<string,TidyScope>()
  for(const m of memories){
    const project=list.projects.find(p=>p.id===m.project_id),team=!!m.team_id
    if(!project||m.status==='archived'||!team&&!m.mine)continue
    const key=`${project.id}:${team}`,scope=scopes.get(key)||{project,team,memories:[],last:list.organize.reviews.find(r=>r.project_id===project.id&&!!r.team_id===team)}
    scope.memories.push(m);scopes.set(key,scope)
  }
  return [...scopes.values()]
}
// newIn counts the memories saved since a scope was last organized.
export const newIn=({memories,last}:TidyScope)=>last?memories.filter(m=>m.created_at>last.created_at).length:memories.length
export const suggestionsOf=(list:MemoryList,memories:ProjectMemory[])=>{
  const ids=new Set(memories.map(m=>m.id))
  return list.organize.suggestions.filter(s=>s.memories.every(m=>ids.has(m.id)))
}

// codeOf finds the code a suggested memory is about among that of its sources.
export function codeOf(content:MemoryContent,from:ProjectMemory[]):CodeCheck|undefined{
  const at=content.anchors?.[0],known=from.flatMap(m=>m.check?.anchors||[]).filter(a=>a.code?.length&&a.path===at?.path)
  return at&&(known.find(a=>a.start<=at.end&&a.end>=at.start)||known[0])
}

// ribbons ties what goes in to what comes of it. One side has a single card,
// whose edge is shared by the others.
type Box={x:number;y:number;w:number;h:number}
export function ribbons(from:Box[],to:Box[]){
  const lane=(b:Box,i:number,n:number)=>{const pad=36,w=(b.w-2*pad)/n,gap=n>1?5:0;return [b.x+pad+i*w+gap,b.x+pad+(i+1)*w-gap]}
  return from.flatMap((a,i)=>to.map((b,j)=>{
    const [p,q]=lane(a,j,to.length),[u,v]=lane(b,i,from.length),y=a.y+a.h,z=b.y,mid=(y+z)/2
    return {from:i,d:`M${p} ${y}C${p} ${mid} ${u} ${mid} ${u} ${z}L${v} ${z}C${v} ${mid} ${q} ${mid} ${q} ${y}Z`}
  }))
}

export const countText=(counts:MemoryReview['counts'],t:T,of?:string)=>{
  const n=new Map<SuggestionAction,number>()
  for(const c of counts)if(!of||c.status===of)n.set(c.action,(n.get(c.action)||0)+c.n)
  return [...n].map(([action,count])=>t(COUNTED[action],{n:count})).join(' · ')
}
const COUNTED:Record<SuggestionAction,string>={merge:'{n} to merge',rewrite:'{n} to rewrite',split:'{n} to split',archive:'{n} to archive',conflict:'{n} contradictions',rule:'{n} for the rules',share:'{n} to share'}
export const total=(counts:MemoryReview['counts'],status:string)=>counts.reduce((n,c)=>c.status===status?n+c.n:n,0)
