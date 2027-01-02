import { Archive, type Icon } from '../icons'

// Empty says that a list has nothing in it; the icon is that of what it lists.
export function Empty({title,text,icon:Mark=Archive}:{title:string;text:string;icon?:Icon}){
  return <div className="empty"><span><Mark size={20}/></span><strong>{title}</strong><p>{text}</p></div>
}
