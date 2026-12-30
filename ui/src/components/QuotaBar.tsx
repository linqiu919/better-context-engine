import { useI18n } from '../i18n'
import { compact } from '../lib/format'

// QuotaBar renders one allowance as a labelled progress bar: neutral while
// there is room, amber from 80% with what is left, red once it is used up.
export function QuotaBar({label,used,limit,format=compact}:{label:string;used:number;limit:number;format?:(v:number)=>string}){
  const {t}=useI18n()
  const share=limit>0?used/limit:0
  const tone=share>=1?' over':share>=.8?' near':''
  return <div className={`quota-bar${tone}`}>
    <div className="quota-bar-head"><span>{label}</span><strong>{format(used)} / {format(limit)}</strong></div>
    <div className="quota-track"><i className="quota-fill" style={{width:`${Math.min(100,share*100)}%`}}/></div>
    {tone&&<small>{t('{n} left',{n:format(Math.max(0,limit-used))})}</small>}
  </div>
}
