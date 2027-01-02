import { Activity, BarChart, Bell, Box, Briefcase, Building, Chip, CodeBox, DocKey, DocSearch, DocTime, Key, LogIn, Settings, Sliders, User, UserCard, Users, type Icon } from './icons'
import type { Team, User as Account } from './types'

export type Release={version:string;notes:string;url:string}
// client is the MCP client that last connected with the account.
// news_since is there after an upgrade the user has not read about: the release
// they know, or empty. setup (administrators) opens the setup guide.
// model_calls_missing (administrators) counts the requests to models that the
// log could not store.
// team_mode is set where teams exist; teams are the ones the user is in.
export type AuthState={
  user:Account; csrf_token:string; has_password:boolean; email_domains:string[]; passkey_origin:string
  client?:{version:string;latest:string;outdated:boolean;seen_at:string}; news_since?:string; setup?:boolean; update?:Release
  model_calls_missing?:number
  team_mode?:boolean; can_create_team?:boolean; teams?:Team[]
}

export type SectionKey='profile'|'tokens'|'usage'|'general'|'users'|'projects'|'login'|'health'|'models'|'retrieval'|'notify'|'audit'|'teams'|'members'|'repos'|'team-tokens'|'team-audit'|'team'
// Section is one entry of the settings. tabs are its parts, the first being
// the one an address without a tab opens; finds names what the settings search
// matches besides the label. All are i18n keys. manage limits a section of a
// team to those who manage it.
export type Section={key:SectionKey;icon:Icon;label:string;tabs?:[string,string][];finds:string[];manage?:boolean}
export const personalSections:Section[]=[
  {key:'profile',icon:User,label:'Profile',finds:['Avatar','Email','Passkeys','Max output per retrieval (tokens)','Project memories','Auto-clean idle projects']},
  {key:'tokens',icon:Key,label:'Access tokens',finds:['Personal token','Scopes','MCP client']},
  {key:'usage',icon:BarChart,label:'Usage details',tabs:[['','Usage'],['calls','Model calls']],finds:['MCP usage','Today’s quota','Storage','Model calls']},
]
// teamSections are the settings of the team whose space is open.
export const teamSections:Section[]=[
  {key:'members',icon:Users,label:'Member management',finds:['Invite member','Role','Pending invitations']},
  {key:'repos',icon:CodeBox,label:'Code repositories',finds:['Add repository']},
  {key:'team-tokens',icon:DocKey,label:'Team tokens',finds:['Scopes','New token'],manage:true},
  {key:'team-audit',icon:DocTime,label:'Activity',finds:['Actor'],manage:true},
  {key:'team',icon:Briefcase,label:'Team information',finds:['Team name','Storage','Check shared memories','Leave team','Dissolve team']},
]
export const platformSections:Section[]=[
  {key:'general',icon:Settings,label:'General',finds:['How BCE is used','Setup guide','Company name','Company icon','Links','Allow creating cloud projects','Check for new versions']},
  {key:'users',icon:UserCard,label:'User management',finds:['New user','Role','User quota']},
  {key:'teams',icon:Building,label:'Team management',finds:['New team','Storage limit (MB)','Dissolve team']},
  {key:'projects',icon:Box,label:'Project management',finds:['Vector coverage','Storage','Owner']},
  {key:'login',icon:LogIn,label:'Login & signup',finds:['Allow self-service signup','Allowed email domains','OAuth2 login','LinuxDo']},
  {key:'health',icon:Activity,label:'Monitoring',tabs:[['','Performance'],['usage','Usage']],finds:['Latency','Cache hit rate','Per-user usage']},
  {key:'models',icon:Chip,label:'Model services',finds:['Embedding model','Reranker model','Enhancer model','Summary model','Language model provider','Organizing model','Thinking effort']},
  {key:'retrieval',icon:Sliders,label:'Search & quotas',tabs:[['','Search tuning'],['quota','Quotas']],finds:['RRF fusion weights','Retrieval strategy','Default quotas','Rate limits (per minute)']},
  {key:'notify',icon:Bell,label:'Notifications & announcements',tabs:[['','Notifications'],['announcements','Announcements']],finds:['Notification channels','Publish announcement']},
  {key:'audit',icon:DocSearch,label:'Audit log',tabs:[['','Activity'],['calls','Model calls'],['config','Change history']],finds:['Model calls','Log settings','Change history']},
]
export const isManager=(team?:Team)=>team?.role==='owner'||team?.role==='admin'
// openSections groups the sections the user may open while in the space of team.
export function openSections({user,team_mode}:AuthState,team?:Team):{personal:Section[];team:Section[];platform:Section[]}{
  return {
    personal:personalSections,
    team:team?teamSections.filter(s=>!s.manage||isManager(team)):[],
    platform:user.role==='admin'?platformSections.filter(s=>s.key!=='teams'||team_mode):[],
  }
}
const allSections=[...personalSections,...teamSections,...platformSections]
export const sectionOf=(key:SectionKey)=>allSections.find(s=>s.key===key)!

const PROJECT_TABS=['search','rules','memory','settings'] as const
export type ProjectTab=''|typeof PROJECT_TABS[number]
export type Route={view:'overview'}|{view:'projects'}|{view:'project';name:string;tab:ProjectTab}|{view:'rules'}|{view:'memory'}|{view:'rule-import';project:string;file:string}|{view:'settings';section:SectionKey;tab:string}

// Addresses from before 0.6.0, so bookmarks keep working.
const MOVED:Record<string,string>={
  repositories:'projects',search:'projects',account:'settings/profile','mcp-usage':'settings/usage',users:'settings/users','all-repositories':'settings/projects',
  analytics:'settings/health','mcp-admin':'settings/health/usage',infrastructure:'settings/general',quota:'settings/retrieval/quota',announcements:'settings/notify/announcements',audit:'settings/audit',
}

// parsePath reads a console address (the hash without '#'); null means it is
// not one.
export function parsePath(path:string):Route|null{
  const [view,first='',second='',third='']=(MOVED[path]||path).split('/')
  if((view==='overview'||view==='memory')&&!first)return {view}
  if(view==='projects'){
    if(!first)return {view}
    try{return {view:'project',name:decodeURIComponent(first),tab:PROJECT_TABS.find(tab=>tab===second)||''}}catch{return {view}}
  }
  if(view==='rules'){
    if(first!=='import')return {view}
    try{return {view:'rule-import',project:decodeURIComponent(second),file:decodeURIComponent(third)}}catch{return {view}}
  }
  if(view==='settings'){
    const section=allSections.find(s=>s.key===(first||'profile'))
    if(section)return {view,section:section.key,tab:section.tabs?.some(([key])=>key===second)?second:''}
  }
  return null
}
export const projectPath=(name:string,tab:ProjectTab='')=>`projects/${encodeURIComponent(name)}${tab&&`/${tab}`}`
export const settingsPath=(section:SectionKey,tab='')=>`settings/${section}${tab&&`/${tab}`}`
// importPath opens the import of rules, already reading the file when one of a
// project (by its ID among the projects rules can be for) is given.
export const importPath=(project='',file='')=>['rules/import',project,file].filter(Boolean).map((part,i)=>i?encodeURIComponent(part):part).join('/')
export const pathOf=(r:Route)=>r.view==='rule-import'?importPath(r.project,r.file):r.view==='project'?projectPath(r.name,r.tab):r.view==='settings'?settingsPath(r.section,r.tab):r.view

// configTab tells which part of the system configuration a route edits. These
// parts share one draft and one save bar.
export type ConfigTab='general'|'auth'|'models'|'tuning'|'notify'|'history'
const CONFIG_TABS:Partial<Record<SectionKey,[string,ConfigTab]>>={general:['','general'],login:['','auth'],models:['','models'],retrieval:['','tuning'],notify:['','notify'],audit:['config','history']}
export const configTab=(r:Route):ConfigTab|null=>{
  const at=r.view==='settings'?CONFIG_TABS[r.section]:undefined
  return at&&r.view==='settings'&&r.tab===at[0]?at[1]:null
}
export const configPath=(tab:ConfigTab)=>{const [section,[key]]=(Object.entries(CONFIG_TABS) as [SectionKey,[string,ConfigTab]][]).find(([,v])=>v[1]===tab)!;return settingsPath(section,key)}
