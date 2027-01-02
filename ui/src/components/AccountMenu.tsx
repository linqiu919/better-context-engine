import { Bell, BookOpen, Key, LogOut, MoreVertical, Package, Settings, Sparkles, Terminal, Upgrade, type Icon } from '../icons'
import type { AuthState } from '../nav'
import { settingsPath } from '../nav'
import { useI18n } from '../i18n'
import { usePopover } from '../hooks/usePopover'
import { Avatar } from './Avatar'
import { LanguageSwitch } from './LangThemeSwitch'
import { useSite } from './Site'
import { ThemeSwitch } from './ThemeSwitch'
import { McpMark } from './ToolMarks'

// AccountMenu is the bottom of the sidebar: who is signed in, and behind it
// everything that is needed now and then. A blue dot means a newer version is
// available.
export function AccountMenu({auth,version,offline,onNavigate,onAnnouncement,onUpdate,onNews,onSignOut}:{auth:AuthState;version?:string;offline:boolean;onNavigate:(path:string)=>void;onAnnouncement:()=>void;onUpdate:()=>void;onNews:()=>void;onSignOut:()=>void}){
  const {t}=useI18n()
  const {docs_url,ecosystem_url,nav_mcp,nav_skill}=useSite()
  const {root,trigger,open,setOpen}=usePopover()
  const {user,update}=auth
  const item=(label:string,Mark:Icon,run:()=>void,dot?:boolean)=><button type="button" onClick={()=>{setOpen(false);run()}}><Mark size={17}/><span>{label}</span>{dot&&<i className="update-dot"/>}</button>
  const link=(label:string,mark:React.ReactNode,href:string)=><a href={href} target="_blank" rel="noopener noreferrer" onClick={()=>setOpen(false)}>{mark}<span>{label}</span></a>
  return <div className="account-menu" ref={root}>
    {open&&<div className="account-popover">
      {item(t('Settings'),Settings,()=>onNavigate(settingsPath('profile')))}
      {item(t('Access tokens'),Key,()=>onNavigate(settingsPath('tokens')))}
      {item(t('System announcement'),Bell,onAnnouncement)}
      {item(t('What’s new'),Sparkles,onNews)}
      <hr/>
      {docs_url&&link(t('Documentation'),<BookOpen size={17}/>,docs_url)}
      {nav_mcp&&link(t('MCP setup'),<McpMark/>,'#mcp')}
      {nav_skill&&link(t('Skill setup'),<Terminal size={17}/>,'#skill')}
      {ecosystem_url&&link(t('Ecosystem plugins'),<Package size={17}/>,ecosystem_url)}
      {(docs_url||nav_mcp||nav_skill||ecosystem_url)&&<hr/>}
      {update&&<>{item(t('Update to {v}',{v:update.version}),Upgrade,onUpdate,true)}<hr/></>}
      <div className="account-prefs"><span>{t('Language & theme')}</span><LanguageSwitch/><ThemeSwitch/></div>
      <hr/>
      {item(t('Sign out'),LogOut,onSignOut)}
    </div>}
    <button ref={trigger} type="button" className="account-trigger" aria-expanded={open} aria-label={t('Account menu')} onClick={()=>setOpen(v=>!v)}>
      <Avatar user={user}/>
      <span className="account-name"><strong>{user.linuxdo_username||user.username}</strong>
        <small role="status">{offline?t('Reconnecting'):version}{update&&!offline&&<i className="update-dot" title={t('Update to {v}',{v:update.version})}/>}</small></span>
      <MoreVertical size={15}/>
    </button>
  </div>
}
