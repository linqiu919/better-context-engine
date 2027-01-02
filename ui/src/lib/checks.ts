import type { Problem } from '../hooks/useCheck'

type T=(key:string,values?:Record<string,string|number>)=>string
// say puts the name of a field into a sentence, with a space where Chinese meets
// Latin letters.
const say=(t:T,key:string,values:Record<string,string|number>)=>t(key,values).replace(/([\u4e00-\u9fff])(?=[A-Za-z0-9(])/g,'$1 ').replace(/([A-Za-z0-9)])(?=[\u4e00-\u9fff])/g,'$1 ')
// What can be wrong with a field, in words; label is its translated name.
export const LIMIT_MAX={storage:1048576,daily:1000000,rpm:100000}

export const need=(t:T,label:string,value:string):Problem=>!value.trim()&&say(t,'{field} is required.',{field:label})
// Spaces can be part of a password.
export const needSecret=(t:T,label:string,value:string):Problem=>!value&&say(t,'{field} is required.',{field:label})
export const needChoice=(t:T,label:string,value:string):Problem=>!value&&say(t,'Choose an option for {field}.',{field:label})
export const address=(t:T,label:string,value:string):Problem=>{
  const text=value.trim()
  if(!text)return false
  try{if(/^https?:\/\/[^\s/?#@]+/i.test(text)&&new URL(text).hostname)return false}catch{/* not an address */}
  return say(t,'{field} must be a complete address starting with http:// or https://.',{field:label})
}
export const needAddress=(t:T,label:string,value:string):Problem=>need(t,label,value)||address(t,label,value)
// whole checks a number field; max and min belong to the range.
export const whole=(t:T,label:string,value:string|number,min:number,max:number,optional=false):Problem=>{
  const text=String(value).trim(),n=Number(text)
  if(!text)return !optional&&say(t,'{field} is required.',{field:label})
  return !(Number.isInteger(n)&&n>=min&&n<=max)&&say(t,'{field} must be a whole number from {min} to {max}.',{field:label,min,max})
}
export const emailAddress=(t:T,value:string):Problem=>!!value.trim()&&!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value.trim())&&t('Enter a complete email address, such as name@example.com.')
export const userName=(t:T,value:string):Problem=>need(t,t('Username'),value)||!/^[A-Za-z0-9._-]{3,32}$/.test(value.trim())&&t('username must be 3-32 characters (letters, digits, . _ -)')
export const newPassword=(t:T,label:string,value:string):Problem=>needSecret(t,label,value)||[...value].length<10&&t('password must contain at least 10 characters')
export const sameAs=(t:T,value:string,first:string):Problem=>!value&&t('Enter the password again.')||value!==first&&t('The two passwords do not match.')
export const emailDomains=(t:T,value:string):Problem=>{
  const list=value.toLowerCase().split(/[\s,;，、；]+/).filter(Boolean).map(d=>d.replace(/^@/,''))
  return !(list.length<=50&&list.every(d=>/^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$/.test(d)))&&t('Enter domains such as gmail.com, separated by commas.')
}

// SettingProblem is a field of the system settings, whether the page shows it
// now, and what is wrong with it. A hidden value that is wrong is not saved.
export type SettingProblem=[key:string,shown:boolean,problem:Problem]
