import { Input } from '@geist-ui/core'
import { useI18n } from '../i18n'

// Required fields carry no mark; those that may stay empty say so.
export function Optional(){
  const {t}=useI18n()
  return <em className="optional">{t('optional')}</em>
}

// FieldError says what is wrong with the field above it.
export function FieldError({text}:{text?:string}){return text?<small className="field-error" role="alert">{text}</small>:null}

type Props={label:string;value:string;onChange:(value:string)=>void;error?:string;hint?:React.ReactNode;optional?:boolean;secret?:boolean;number?:boolean}
  &Pick<React.InputHTMLAttributes<HTMLInputElement>,'autoFocus'|'autoComplete'|'placeholder'|'maxLength'|'min'|'max'>

// TextField is a labelled input of a dialog or of the login page.
export function TextField({label,value,onChange,error,hint,optional,secret,number,autoComplete=secret?'new-password':'off',...rest}:Props){
  const Box=(secret?Input.Password:Input) as typeof Input
  return <div className={`field${error?' bad':''}`}>
    <Box crossOrigin="" width="100%" {...(number&&{htmlType:'number' as const})} {...rest} autoComplete={autoComplete} aria-invalid={!!error||undefined} value={value} onChange={e=>onChange(e.target.value)}>{label}{optional&&<Optional/>}</Box>
    <FieldError text={error}/>
    {hint&&<p className="modal-hint">{hint}</p>}
  </div>
}
