import { Search } from '../icons'

// SearchBox filters what a page shows, beside its title.
export function SearchBox({value,label,onChange}:{value:string;label:string;onChange:(v:string)=>void}){
  return <label className="table-search compact"><Search size={13}/><input value={value} onChange={e=>onChange(e.target.value)} placeholder={label} aria-label={label}/></label>
}
