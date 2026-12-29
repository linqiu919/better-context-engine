// PageHeader without a description keeps its actions beside the title on every
// width; tabs form a second row that sticks along with it.
export function PageHeader({title,description,actions,tabs}:{title:string;description?:string;actions?:React.ReactNode;tabs?:React.ReactNode}){
  return <div className={`page-header${description?'':' compact'}${tabs?' with-tabs':''}`}>
    <div className="page-header-copy"><h1>{title}</h1>{description&&<p>{description}</p>}</div>
    {actions&&<div className="page-actions">{actions}</div>}
    {tabs}
  </div>
}
