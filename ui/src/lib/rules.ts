import type { DevRule, ProjectRow, RuleList, RuleProject, RuleSettings, RuleTrigger } from '../types'
import type { Problem } from '../hooks/useCheck'
import { need } from './checks'
import { isManaged } from './projects'

// When a rule is given to an agent: the name and what it means.
export const TRIGGERS:Record<RuleTrigger,[string,string]>={
  always:['Always','with every task'],topic:['By topic','when the task is about it'],files:['By file','when these files are involved'],manual:['On request','only when named'],
}
export const TRIGGER_KEYS=Object.keys(TRIGGERS) as RuleTrigger[]

type T=(key:string,values?:Record<string,string|number>)=>string

// scopeName says whom a rule is for; on the page of a project its own rules are
// those of "this project".
export const scopeName=(r:DevRule,list:RuleList,t:T,project?:RuleProject)=>r.scope==='org'?t('Company'):r.scope==='user'?t('Own'):r.scope==='team'?list.teams.find(v=>v.id===r.team_id)?.name||t('Team'):project?t('This project'):r.project||''
export const scopeKey=(r:DevRule)=>[r.scope,r.team_id,r.project_key].filter(Boolean).join(':')

// projectOf finds what rules call the project of these rows.
export const projectOf=(list:Pick<RuleList,'projects'>,name:string,rows:ProjectRow[])=>list.projects.find(p=>rows.some(r=>isManaged(r)&&!!r.id&&p.cloud.includes(r.id)))||list.projects.find(p=>rows.some(r=>!isManaged(r))&&p.workspaces.includes(name))
const applies=(r:DevRule,p?:RuleProject)=>(!r.team_id||r.team_id===p?.team_id)&&(r.scope!=='project'||!!r.project_key&&!!p?.keys.includes(r.project_key))
export const rulesOfProject=(list:RuleList,p?:RuleProject)=>list.rules.filter(r=>applies(r,p))
// ofSpace: a team's space leaves out the rules of other teams, the user's own
// shows all that can reach them.
export const ofSpace=(r:Pick<DevRule,'scope'|'team_id'>,teamID='')=>!teamID||r.team_id===teamID||r.scope==='org'||r.scope==='user'
export const activeCount=(rules:DevRule[])=>rules.filter(r=>r.status==='active').length

// A target is whom new rules are for, as one string: org, user, team:ID or
// project:ID.
export type Target=string
export function targets(list:RuleList,t:T):[Target,string][]{
  return [
    ...list.can_edit_org?[['org',t('The whole company')] as [Target,string]]:[],
    ...list.teams.filter(v=>v.can_edit).map(v=>[`team:${v.id}`,t('Team: {name}',{name:v.name})] as [Target,string]),
    ...list.projects.filter(p=>p.can_edit).map(p=>[`project:${p.id}`,t('Project: {name}',{name:p.label})] as [Target,string]),
    ['user',t('Only me, in every project')],
  ]
}
export function targetBody(target:Target){
  const at=target.indexOf(':'),id=at<0?'':target.slice(at+1)
  return {scope:at<0?target:target.slice(0,at),team_id:target.startsWith('team:')?id:'',project:target.startsWith('project:')?id:''}
}
// defaultTarget is the project at hand, else the widest the user may write for
// in the open space.
export function defaultTarget(list:RuleList,project?:RuleProject,teamID=''):Target{
  if(project?.can_edit)return `project:${project.id}`
  if(teamID&&list.teams.some(v=>v.id===teamID&&v.can_edit))return `team:${teamID}`
  return !teamID&&list.can_edit_org?'org':'user'
}

export const emptyRule=():RuleSettings=>({title:'',body:'',trigger:'always',must:true,paths:[],topics:[],reason:''})
const lines=(v?:string[])=>(v||[]).map(x=>x.trim()).filter(Boolean)
// cleanRule drops blank lines and what the chosen trigger does not use.
export const cleanRule=(r:RuleSettings):RuleSettings=>({title:r.title.trim(),body:r.body.trim(),trigger:r.trigger,must:r.must,paths:r.trigger==='files'?lines(r.paths):[],topics:r.trigger==='topic'?lines(r.topics):[],reason:r.reason?.trim(),origin:r.origin})
export const complete=(r:RuleSettings)=>{const c=cleanRule(r);return !!c.title&&(c.trigger!=='files'||!!c.paths!.length)&&(c.trigger!=='topic'||!!c.topics!.length)}
// ruleProblems says what keeps a rule from being complete, by field.
export const ruleProblems=(t:T,r:RuleSettings):Record<string,Problem>=>{const c=cleanRule(r);return {
  title:need(t,t('Title'),c.title),
  topics:c.trigger==='topic'&&!c.topics!.length&&t('Describe at least one task.'),
  paths:c.trigger==='files'&&!c.paths!.length&&t('Enter at least one file pattern.'),
}}

// textLines are the first lines of a rule's text without its markup.
export const textLines=(r:RuleSettings,max:number)=>r.body.split('\n').filter(l=>!l.trim().startsWith('```')).map(l=>l.replace(/^\s*(?:[-*+]|\d+[.)]|#+|>)\s+(?:\[[ xX]\]\s+)?/,'').replace(/\*\*|`/g,'').trim()).filter(l=>l&&l!==r.title).slice(0,max)

// overlap is the longest part of text that also stands in topic, as [from, to].
export function overlap(text:string,topic:string):[number,number]|null{
  const a=text.toLowerCase(),b=topic.toLowerCase()
  if(a.length!==text.length)return null
  let best:[number,number]=[0,0]
  for(let i=0;i<a.length;i++)for(let end=i+best[1]-best[0]+1;end<=a.length&&b.includes(a.slice(i,end));end++)best=[i,end]
  const found=a.slice(...best).trim()
  return found.length>=(/[^\x00-\x7f]/.test(found)?2:4)?best:null
}
// exampleFile is a path the pattern matches.
export const exampleFile=(pattern:string)=>pattern.replace(/\{([^,}]*)[^}]*\}/g,'$1').replace(/\*\*\/(?=.)/g,'').replace(/\/$/,'/**').replace(/\*+/g,'example')

export function ruleHas(r:DevRule,query:string){
  const text=[r.title,r.body,r.reason,r.project,...r.topics||[],...r.paths||[]].join('\n').toLowerCase()
  return query.toLowerCase().split(/\s+/).filter(Boolean).every(w=>text.includes(w))
}
// crowded finds the project whose rules for every task are more than an agent
// gets in full, the worst one when there are several.
export function crowded(list:RuleList,rules:DevRule[],project?:RuleProject){
  const always=rules.filter(r=>r.status==='active'&&r.trigger==='always')
  const loads=(project?[project]:list.projects).map(p=>{const own=always.filter(r=>applies(r,p));return {project:p.label,count:own.length,tokens:own.reduce((n,r)=>n+r.tokens,0)}})
  return loads.filter(v=>v.count>1&&v.tokens>list.always_limit).sort((a,b)=>b.tokens-a.tokens)[0]
}
