import { FieldError, Optional } from './Field'

// SettingRow is one setting: what it is on the left, its control on the right.
// inline keeps both on one line (switches); changed marks an unsaved edit and
// error says what is wrong with the value.
export function SettingRow({label,hint,changed,inline,optional,error,children}:{label:React.ReactNode;hint?:React.ReactNode;changed?:boolean;inline?:boolean;optional?:boolean;error?:string;children:React.ReactNode}){
  return <div className={`setting-row${inline?' inline':''}${changed?' changed':''}`}>
    <div className="setting-row-label"><strong>{label}{optional&&<Optional/>}</strong>{hint&&<small>{hint}</small>}</div>
    <div className="setting-row-control">{children}<FieldError text={error}/></div>
  </div>
}
export function Toggle({label,checked,disabled,onChange}:{label:string;checked:boolean;disabled?:boolean;onChange:(checked:boolean)=>void}){
  return <label className="toggle"><input type="checkbox" aria-label={label} checked={checked} disabled={disabled} onChange={e=>onChange(e.target.checked)}/><span/></label>
}
