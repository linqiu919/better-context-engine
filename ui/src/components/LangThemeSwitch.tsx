import { Moon, Sun } from '../icons'
import { useI18n } from '../i18n'

export function LanguageSwitch(){
  const {t,language,toggleLanguage}=useI18n()
  return <button className="language-switch" onClick={toggleLanguage} aria-label={t('Switch language')}>{language==='zh'?'EN':'中文'}</button>
}

// LangThemeSwitch is the language + theme toggle pair of the pages outside the
// console.
export function LangThemeSwitch({dark,toggleTheme}:{dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  return <>
    <LanguageSwitch/>
    <button className="icon-button" onClick={toggleTheme} aria-label={t('Toggle theme')}>{dark?<Sun size={17}/>:<Moon size={17}/>}</button>
  </>
}
