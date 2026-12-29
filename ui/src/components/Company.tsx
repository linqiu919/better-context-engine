import { createContext, useContext, useMemo, useState } from 'react'
import { useI18n } from '../i18n'

type Company={name:string;icon:string}
type CompanyContextValue=Company&{setCompany:(company:Company)=>void}
const CompanyContext=createContext<CompanyContextValue>({name:'',icon:'',setCompany:()=>{}})

// CompanyProvider holds the operator's own name and icon: set once from the
// public configuration, and again when an administrator saves new ones.
export function CompanyProvider({children}:{children:React.ReactNode}){
  const [company,setCompany]=useState<Company>({name:'',icon:''})
  const value=useMemo(()=>({...company,setCompany}),[company])
  return <CompanyContext.Provider value={value}>{children}</CompanyContext.Provider>
}
export const useCompany=()=>useContext(CompanyContext)

// CompanyLockup draws whichever of icon and name is configured, or nothing.
// Long names end in an ellipsis; the title carries the whole name.
export function CompanyLockup({name,icon,className=''}:Company&{className?:string}){
  const {t}=useI18n()
  if(!name&&!icon)return null
  return <span className={`company ${className}`}>
    {icon&&<img src={icon} alt={name||t('Company icon')} title={name||undefined}/>}
    {name&&<b title={name}>{name}</b>}
  </span>
}
