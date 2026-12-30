import type { Activity } from '@geist-ui/icons'
import { InfoTip } from './InfoTip'

// Panel is a titled card. sub is a line under the title, info an explanation
// behind an "i"; flush drops the body padding for tables and setting rows.
export function Panel({title,icon:Icon,sub,info,meta,actions,flush,className,children}:{title:string;icon?:typeof Activity;sub?:string;info?:string;meta?:string;actions?:React.ReactNode;flush?:boolean;className?:string;children?:React.ReactNode}){
  return <section className={`panel${className?` ${className}`:''}`}>
    <div className={`panel-head${sub?' with-sub':''}`}>
      {Icon&&<Icon size={16}/>}
      <div className="panel-title"><h2>{title}</h2>{info&&<InfoTip text={info}/>}{sub&&<p>{sub}</p>}</div>
      {meta&&<span>{meta}</span>}{actions}
    </div>
    {children&&(flush?children:<div className="panel-body">{children}</div>)}
  </section>
}
