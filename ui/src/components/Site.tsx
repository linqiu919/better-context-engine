import { createContext, useContext, useMemo, useState } from 'react'
import { BrandLogo } from '../BrandLogo'
import { BookOpen, Package, Terminal } from '../icons'
import type { SiteView } from '../types'
import { useI18n } from '../i18n'
import { McpMark } from './ToolMarks'

// Links stay hidden until the configuration arrives, so one an administrator
// removed never flashes by.
const EMPTY:SiteView={company_name:'',company_icon:'',docs_url:'',ecosystem_url:'',github_url:'',nav_mcp:false,nav_skill:false}
const SiteContext=createContext<SiteView&{setSite:(site:SiteView)=>void}>({...EMPTY,setSite:()=>{}})

// SiteProvider holds what the operator set for every page's frame: name, icon
// and links. It is filled once from the public configuration, and again when
// an administrator saves new values.
export function SiteProvider({children}:{children:React.ReactNode}){
  const [site,setSite]=useState<SiteView>(EMPTY)
  const value=useMemo(()=>({...site,setSite}),[site])
  return <SiteContext.Provider value={value}>{children}</SiteContext.Provider>
}
export const useSite=()=>useContext(SiteContext)

// SiteMark is the company's icon, or the logo of BCE without one.
export function SiteMark(){
  const {company_icon}=useSite()
  return company_icon?<img src={company_icon} alt=""/>:<BrandLogo size={22}/>
}

// CompanyLockup draws whichever of icon and name is configured, or nothing.
// Long names end in an ellipsis; the title carries the whole name.
export function CompanyLockup({name,icon}:{name:string;icon:string}){
  const {t}=useI18n()
  if(!name&&!icon)return null
  return <span className="company">
    {icon&&<img src={icon} alt={name||t('Company icon')} title={name||undefined}/>}
    {name&&<b title={name}>{name}</b>}
  </span>
}

const external={target:'_blank',rel:'noopener noreferrer'}
// PageLinks are the top bar entries to the documentation, the MCP page and the
// Agent Skill page. The console opens the last two in a new tab.
export function PageLinks({newTab}:{newTab?:boolean}){
  const {t}=useI18n()
  const {docs_url,nav_mcp,nav_skill}=useSite()
  const page=newTab?external:{}
  return <>
    {docs_url&&<a className="icon-button" href={docs_url} {...external} aria-label={t('Open documentation')}><BookOpen size={17}/></a>}
    {nav_mcp&&<a className="icon-button" href="#mcp" {...page} aria-label={t('MCP server page')}><McpMark/></a>}
    {nav_skill&&<a className="icon-button" href="#skill" {...page} aria-label={t('Agent Skill page')}><Terminal size={17}/></a>}
  </>
}
export function EcosystemLink(){
  const {t}=useI18n()
  const {ecosystem_url}=useSite()
  return ecosystem_url?<a className="icon-button ecosystem-link" href={ecosystem_url} {...external} aria-label={t('Ecosystem plugins')}><Package size={17}/></a>:null
}
