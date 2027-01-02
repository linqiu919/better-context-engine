import { createContext, useContext, useState } from 'react'
import { createPortal } from 'react-dom'

// SettingsFrame draws the title and tabs of a settings section right away;
// the page inside only adds its actions to them. team names the team a section
// of its settings is about.
const Frame=createContext<{slot:HTMLElement|null}|null>(null)
export function SettingsFrame({title,team,tabs,children}:{title:string;team?:string;tabs?:React.ReactNode;children:React.ReactNode}){
  const [slot,setSlot]=useState<HTMLElement|null>(null)
  return <>
    <div className={`page-header compact${tabs?' with-tabs':''}`}><div className="page-header-copy"><h1>{title}</h1>{team&&<span className="header-team" title={team}>{team}</span>}</div><div className="page-actions" ref={setSlot}/>{tabs}</div>
    <Frame.Provider value={{slot}}>{children}</Frame.Provider>
  </>
}

// PageHeader without a description keeps its actions beside the title on every
// width; tabs form a second row that sticks along with it.
export function PageHeader({title,description,status,actions,tabs}:{title:string;description?:string;status?:React.ReactNode;actions?:React.ReactNode;tabs?:React.ReactNode}){
  const frame=useContext(Frame)
  if(frame)return <>{frame.slot&&actions&&createPortal(actions,frame.slot)}</>
  return <div className={`page-header${description?'':' compact'}${tabs?' with-tabs':''}`}>
    <div className="page-header-copy"><h1>{title}</h1>{status}{description&&<p>{description}</p>}</div>
    {actions&&<div className="page-actions">{actions}</div>}
    {tabs}
  </div>
}
