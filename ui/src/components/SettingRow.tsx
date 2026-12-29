// SettingRow is one setting: what it is on the left, its control on the right.
// inline keeps both on one line (switches); changed marks an unsaved edit.
export function SettingRow({label,hint,changed,inline,children}:{label:React.ReactNode;hint?:React.ReactNode;changed?:boolean;inline?:boolean;children:React.ReactNode}){
  return <div className={`setting-row${inline?' inline':''}${changed?' changed':''}`}>
    <div className="setting-row-label"><strong>{label}</strong>{hint&&<small>{hint}</small>}</div>
    <div className="setting-row-control">{children}</div>
  </div>
}
export function Toggle({label,checked,disabled,onChange}:{label:string;checked:boolean;disabled?:boolean;onChange:(checked:boolean)=>void}){
  return <label className="toggle"><input type="checkbox" aria-label={label} checked={checked} disabled={disabled} onChange={e=>onChange(e.target.checked)}/><span/></label>
}
