import type { Icon } from '../icons'

export function NavItem({label,icon:Mark,count,active,href,onClick}:{label:string;icon?:Icon;count?:number;active:boolean;href:string;onClick:()=>void}){
  return <a className={`nav-item ${active?'active':''}`} href={href} onClick={e=>{if(e.metaKey||e.ctrlKey||e.shiftKey)return;e.preventDefault();onClick()}} title={label} aria-current={active?'page':undefined}>
    {Mark&&<Mark size={17} solid={active}/>}<span>{label}</span>{!!count&&<em>{count}</em>}
  </a>
}
