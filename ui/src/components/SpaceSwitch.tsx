import { Check, ChevronDown, Plus, User, Users, type Icon } from '../icons'
import type { Team } from '../types'
import { useI18n } from '../i18n'
import { usePopover } from '../hooks/usePopover'
import { SiteMark, useSite } from './Site'

// SpaceSwitch is the top of the sidebar where teams exist: whose projects are
// shown, and behind it the other spaces.
export function SpaceSwitch({teams,team,canCreate,onChoose,onCreate}:{teams:Team[];team?:Team;canCreate:boolean;onChoose:(space:string)=>void;onCreate:()=>void}){
  const {t}=useI18n()
  const {company_name}=useSite()
  const {root,trigger,open,setOpen}=usePopover()
  const item=(key:string,label:string,Mark:Icon,run:()=>void,active?:boolean)=><button key={key} type="button" aria-current={active||undefined} onClick={()=>{setOpen(false);run()}}><Mark size={17}/><span title={label}>{label}</span>{active&&<Check size={15}/>}</button>
  const name=team?.name||t('Personal space')
  return <div className="space-switch" ref={root}>
    <button ref={trigger} type="button" className="brand" aria-expanded={open} aria-label={t('Switch space')} onClick={()=>setOpen(v=>!v)}><SiteMark/><strong title={name}>{name}</strong><ChevronDown size={14}/></button>
    {open&&<div className="account-popover space-popover">
      {item('',t('Personal space'),User,()=>onChoose(''),!team)}
      <hr/>
      <span className="space-label">{company_name||t('Teams')}</span>
      {teams.length>0?<div className="space-list">{teams.map(v=>item(v.id,v.name,Users,()=>onChoose(v.id),v.id===team?.id))}</div>:<p className="space-empty">{t('You are not in a team yet.')}</p>}
      {canCreate&&<><hr/>{item('new',t('New team'),Plus,onCreate)}</>}
    </div>}
  </div>
}
