import { Monitor, Moon, Sun } from '../icons'
import { useI18n } from '../i18n'
import { useGlide } from '../hooks/useGlide'
import { useTheme } from '../hooks/useTheme'

const MODES=[['light','Light',Sun],['dark','Dark',Moon],['system','Match system',Monitor]] as const

// ThemeSwitch picks light, dark or whatever the device uses.
export function ThemeSwitch(){
  const {t}=useI18n()
  const {mode,setMode}=useTheme()
  const glide=useGlide<HTMLDivElement>('button',[mode],{hover:false})
  return <div className="scope-switch theme-switch glide" ref={glide.ref} role="group" aria-label={t('Theme')}>
    {glide.layer}
    {MODES.map(([value,label,Mark])=><button key={value} type="button" className={mode===value?'active':''} aria-pressed={mode===value} aria-label={t(label)} title={t(label)} onClick={()=>setMode(value)}><Mark size={15}/></button>)}
  </div>
}
