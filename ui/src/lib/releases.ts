import { settingsPath } from '../nav'

// What each release brings, written for the people who use it. Texts are i18n
// keys. admin marks what only administrators can act on; path is where in the
// console it is. Add the newest release first; one without an entry (a small
// fix) shows no note.
export type NewsItem={title:string;text:string;path?:string;action?:string;admin?:boolean}
export type ReleaseNews={version:string;summary:string;features:(NewsItem&{icon:'rules'|'memory'|'team'|'company'})[];changes:NewsItem[];upgrade:NewsItem[]}

export const RELEASES:ReleaseNews[]=[
  {
    version:'v0.6.0',
    summary:'Development rules, project memories and team spaces are new.',
    features:[
      {icon:'rules',title:'Development rules',text:'Write down the conventions of your company, team or your own. Agents read the rules that fit a task before they change code.',path:'rules',action:'View rules'},
      {icon:'memory',title:'Project memories',text:'Keep decisions, agreements and known issues that the code does not show. You are reminded to check them when the code changes.',path:'memory',action:'View memories'},
      {icon:'team',title:'Teams',text:'Members share cloud projects, repositories, rules and memories. Administrators turn it on in the settings.',path:settingsPath('general'),action:'Open settings',admin:true},
      {icon:'company',title:'Company sign-in and handover',text:'New colleagues join a team with their company account. When someone leaves, their cloud projects go to a team.',path:settingsPath('login'),action:'Open settings',admin:true},
    ],
    changes:[
      {title:'Simpler console',text:'The menu holds overview, projects, rules and memories. Everything else is in the settings, behind your avatar.'},
      {title:'Sign in with your email',text:'The sign-in page takes your username or the email of your account.'},
    ],
    upgrade:[
      {title:'Nothing to migrate',text:'Projects are not indexed again. Tokens, MCP configurations and old links keep working.'},
      {title:'Update bce-tool for rules and memories',text:'Searching works with earlier versions. The tools for rules and memories need the latest one.'},
    ],
  },
]

const parts=(v:string)=>v.replace(/^v/,'').split('.').map(Number)
export function newer(a:string,b:string){
  const x=parts(a),y=parts(b)
  for(let i=0;i<3;i++)if((x[i]||0)!==(y[i]||0))return (x[i]||0)>(y[i]||0)
  return false
}
// unreadNews lists the releases after the one the user knows, up to the running
// one, newest first. since is undefined when there is nothing to tell.
export const unreadNews=(since:string|undefined,running='')=>since===undefined?[]:RELEASES.filter(r=>(!since||newer(r.version,since))&&!newer(r.version,running))
