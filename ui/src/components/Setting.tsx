import { FieldError } from './Field'

export function Setting({label,error,children}:{label:string;error?:string;children:React.ReactNode}){
  return <label className="setting-field"><span>{label}</span>{children}<FieldError text={error}/></label>
}
