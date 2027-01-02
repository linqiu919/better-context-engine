import type { CodeCheck, MemoryContent, MemoryKind, MemoryList, ProjectMemory, RuleProject } from '../types'

// What a memory is about: the name and what it means.
export const KINDS:Record<MemoryKind,[string,string]>={
  decision:['Decision','what was chosen, and why'],convention:['Convention','how it is done here'],pitfall:['Pitfall','what easily goes wrong'],process:['Process','the steps of a task'],
}
export const KIND_KEYS=Object.keys(KINDS) as MemoryKind[]

type T=(key:string,values?:Record<string,string|number>)=>string

export const teamName=(list:MemoryList,t:T,id='')=>list.teams.find(v=>v.id===id)?.name||t('Team')
export const visibleTo=(m:ProjectMemory,list:MemoryList,t:T)=>m.team_id?teamName(list,t,m.team_id):m.mine?t('Only me'):t('Only {name}',{name:m.author})

export const memoriesOfProject=(list:MemoryList,p?:RuleProject)=>list.memories.filter(m=>!!p?.keys.includes(m.project_key)&&(!m.team_id||m.team_id===p.team_id))
// inSpace: a team's space has what the team knows and what its members keep
// about its projects, the user's own has everything.
export const inSpace=(m:ProjectMemory,list:MemoryList,teamID='')=>!teamID||m.team_id===teamID||m.share_team_id===teamID||!m.team_id&&list.projects.some(p=>p.id===m.project_id&&p.team_id===teamID)

// What a team knows is never archived by itself; somebody looks at it now and
// then instead.
const RECHECK_DAYS=180

// notice is what is up with a memory; todo when the user can settle it. Agents
// look after the code of personal memories themselves; only a team's are for a
// person to check.
export function notice(m:ProjectMemory):{text:string;todo:boolean}|undefined{
  const say=(text:string,todo=m.can_edit)=>({text,todo})
  return m.status==='archived'?undefined
    :m.can_review?say('Wants to be shared',true)
    :m.status==='pending'?say('Waiting to be confirmed')
    :m.status==='outdated'||m.wrong>0?say('Reported as outdated')
    :m.check?.state==='changed'?say('Its code has changed',m.can_edit&&!!m.team_id)
    :m.check?.state==='gone'?say('Its code is gone',m.can_edit&&!!m.team_id)
    :m.team_id&&Date.now()-Date.parse(m.confirmed_at)>RECHECK_DAYS*86400000?say('Not confirmed for 180 days')
    :m.share_state==='suggested'?say('Share with the team?')
    :m.share_state==='requested'?say('Waiting for the team',false):undefined
}
export const isPending=(m:ProjectMemory)=>m.status==='pending'&&m.can_edit&&!m.can_review
export const isTodo=(m:ProjectMemory)=>!!notice(m)?.todo
export const kept=(memories:ProjectMemory[])=>memories.filter(m=>m.status!=='archived')

export function matches(m:ProjectMemory,query:string){
  const words=query.toLowerCase().split(/\s+/).filter(Boolean),text=[m.title,m.body,m.reason,m.project,m.author,...m.anchors?.map(a=>a.path)||[]].join('\n').toLowerCase()
  return words.every(w=>text.includes(w))
}

// The code of a memory in the form people write it: a file, or path:from-to.
export const placeText=(m:MemoryContent&{check?:ProjectMemory['check']})=>(m.anchors||[]).map((a,i)=>{const now=m.check?.anchors?.[i],at=now&&now.state!=='gone'?now:a;return `${at.path}:${at.start}-${at.end}`}).join('\n')
export const parsePlaces=(text:string)=>text.split('\n').map(l=>l.trim()).filter(Boolean).map(line=>{
  const [,path,start,end]=/^(.*?)(?::(\d+)(?:\s*[-–]\s*(\d+))?)?$/.exec(line)!
  return {path,start:Number(start||0),end:Number(end||start||0)}
})

// CodeRow is a line to show: in the place the memory is about, new in it since
// it was confirmed, or gone from it since then (old, which has no number).
export type CodeRow={no?:number;text:string;mark:''|'in'|'new'|'old'}
export function codeRows(at:CodeCheck,old?:string[]|null):CodeRow[]{
  const first=at.code_start||at.start,isNew=new Set(at.changed)
  const rows=(at.code||[]).map((text,i):CodeRow=>{const no=first+i;return {no,text,mark:no<at.start||no>at.end?'':isNew.has(no)?'new':'in'}})
  if(!old)return rows
  const from=at.start-first,now=rows.slice(from,at.end-first+1),same=(i:number,j:number)=>old[i].trim()===now[j].text.trim()
  // common[i][j] is how many lines old[i:] and now[j:] share in order.
  const common=Array.from({length:old.length+1},()=>new Array<number>(now.length+1).fill(0))
  for(let i=old.length-1;i>=0;i--)for(let j=now.length-1;j>=0;j--)common[i][j]=same(i,j)?common[i+1][j+1]+1:Math.max(common[i+1][j],common[i][j+1])
  const merged:CodeRow[]=[]
  let i=0,j=0
  while(i<old.length||j<now.length){
    if(i<old.length&&j<now.length&&same(i,j)){merged.push(now[j++]);i++}
    else if(j>=now.length||i<old.length&&common[i+1][j]>=common[i][j+1]){if(old[i].trim())merged.push({text:old[i],mark:'old'});i++}
    else merged.push(now[j++])
  }
  return [...rows.slice(0,from),...merged,...rows.slice(from+now.length)]
}

// strokes draws lines of code as short bars, one path for each kind of row.
export function strokes(rows:CodeRow[],lineHeight:number,scale:number,width:number){
  const out:Partial<Record<CodeRow['mark'],string>>={}
  rows.forEach((row,n)=>{
    const y=(n+.5)*lineHeight
    for(const m of row.text.replace(/\t/g,'  ').matchAll(/\S+(?: \S{1,3}(?= |$))*/g)){
      const x=m.index!*scale+2,to=Math.min(x+m[0].length*scale-4,width-2)
      if(to>x)out[row.mark]=`${out[row.mark]||''}M${x.toFixed(1)} ${y.toFixed(1)}H${to.toFixed(1)}`
    }
  })
  return out
}
