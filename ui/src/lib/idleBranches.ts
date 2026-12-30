import type { ProjectRow } from '../types'

const DAY=86400000,IDLE_DAYS=7
const TRUNKS=new Set(['main','master','develop','dev','trunk'])

// idleBranches picks the branches and worktrees probably left behind: no
// retrieval for a week while another branch of the same project is in use.
// Trunk branches and cloud projects (published on purpose) never count.
export type IdleBranch={project:ProjectRow;days:number}
export function idleBranches(projects:ProjectRow[],now=Date.now()):IdleBranch[]{
  const idle=(p:ProjectRow)=>now-Date.parse(p.updated_at)>IDLE_DAYS*DAY
  const mcp=projects.filter(p=>p.kind!=='managed')
  const inUse=new Set(mcp.filter(p=>!idle(p)).map(p=>p.name))
  return mcp.filter(p=>p.branch&&!TRUNKS.has(p.branch)&&idle(p)&&inUse.has(p.name))
    .map(p=>({project:p,days:Math.floor((now-Date.parse(p.updated_at))/DAY)}))
}

// Dismissing the reminder is a preference of this browser.
const SNOOZE_KEY='bce-idle-branches-snooze'
export const idleSnoozed=()=>Number(localStorage.getItem(SNOOZE_KEY))>Date.now()
export const snoozeIdle=()=>localStorage.setItem(SNOOZE_KEY,String(Date.now()+30*DAY))
