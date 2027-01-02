import { useEffect, useState } from 'react'
import { Input } from '@geist-ui/core'
import { Select } from './Select'
import { useI18n } from '../i18n'
import { FieldError } from './Field'

// 邮箱域名白名单由后端下发；输入拆成「前缀 + 域名下拉」，
// 粘贴完整邮箱时自动按 @ 拆分（域名在白名单内则同步选中）。
// onChange 给出完整地址，未填完时为空串。
export function EmailField({domains,label,error,autoFocus,onChange}:{domains:string[];label:string;error?:string;autoFocus?:boolean;onChange:(email:string)=>void}){
  const {t}=useI18n()
  const [local,setLocal]=useState(''),[domain,setDomain]=useState(domains[0]||'')
  const email=local.trim()&&domain?`${local.trim()}@${domain}`:''
  const onLocal=(v:string)=>{const i=v.indexOf('@');if(i<0){setLocal(v);return}const dom=v.slice(i+1);setLocal(v.slice(0,i));if(domains.includes(dom))setDomain(dom)}
  // The whitelist may arrive after mount: re-pick when the chosen domain is
  // not one of the offered options.
  useEffect(()=>{if(!domains.includes(domain))setDomain(domains[0]||'')},[domains.join(','),domain])
  useEffect(()=>onChange(email),[email])
  return <div className={`field${error?' bad':''}`}><div className="email-row">
    <Input crossOrigin="" width="100%" autoFocus={autoFocus} autoComplete="off" aria-invalid={!!error||undefined} value={local} onChange={e=>onLocal(e.target.value)}>{label}</Input>
    <span className="email-at" aria-hidden="true">@</span>
    <Select field className="email-domain" label={t('Email provider')} value={domain} options={domains.map(d=>[d,d])} onChange={setDomain}/>
  </div><FieldError text={error}/></div>
}
