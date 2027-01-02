import { useCallback, useEffect, useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { api, type ApiError, setCSRF, setUnauthorizedHandler } from './api'
import type { AuthConfig } from './types'
import { toast } from './components/Toasts'
import { useI18n } from './i18n'
import { parsePath, pathOf } from './nav'
import type { AuthState } from './nav'
import { Console } from './Console'
import { useSite } from './components/Site'
import { Landing } from './site/Landing'
import { McpPage } from './site/McpPage'
import { SkillPage } from './site/SkillPage'
import { Login } from './auth/Login'
import { Register } from './auth/Register'

type Entry='landing'|'login'|'mcp'|'skill'|'register'

// An invitation link carries its token in the hash. It is kept for the tab, so
// it survives signing in elsewhere, and leaves the address at once.
const INVITE_KEY='bce-invite'
const takeInvite=()=>{
  const token=/^#invite=([\w-]+)$/.exec(location.hash)?.[1]
  if(token){sessionStorage.setItem(INVITE_KEY,token);history.replaceState(null,'',location.pathname+location.search+'#login')}
  return sessionStorage.getItem(INVITE_KEY)||''
}

// App holds the session: CSRF bootstrap, the public screens when signed out,
// the console when signed in.
export default function App({dark,toggleTheme}:{dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  const site=useSite()
  const [auth,setAuth] = useState<AuthState|null>(null)
  const [loading,setLoading] = useState(true)
  const [invite,setInvite]=useState(takeInvite)
  // The console address asked for before signing in; signing in opens it.
  const wanted=useRef(parsePath(location.hash.slice(1)))
  // Signed-out routing: the public landing page is the default; '#login',
  // '#register', '#mcp' and '#skill' show their screens, so the browser back
  // button works between them.
  const parseEntry=():Entry=>location.hash==='#login'?'login':location.hash==='#mcp'?'mcp':location.hash==='#skill'?'skill':location.hash==='#register'?'register':'landing'
  const [entry,setEntry] = useState<Entry>(parseEntry)
  // Which sign-in extras exist (registration, Turnstile, OAuth2) depends on
  // deployment configuration; entry points hide until this arrives.
  const [authCfg,setAuthCfg] = useState<AuthConfig|null>(null)
  // The first screen waits for both, so names, links and sign-in buttons do not
  // drop in one after another.
  useEffect(()=>{
    void Promise.all([
      api<AuthState>('/api/v1/me').then(v=>{setCSRF(v.csrf_token);setAuth(v)}).catch(()=>setAuth(null)),
      api<AuthConfig>('/api/v1/auth/config').then(v=>{setAuthCfg(v);site.setSite(v)}).catch(()=>{}),
    ]).then(()=>setLoading(false))
  // eslint-disable-next-line react-hooks/exhaustive-deps
  },[])
  const updateAccount=useCallback((change:Partial<AuthState>)=>setAuth(v=>v&&{...v,...change}),[])
  // Any authenticated request returning 401 drops local session state and sends
  // the user back to #login so expired sessions never leave broken console screens.
  const expire=useCallback(()=>{
    setCSRF('')
    setAuth(prev=>{
      if(!prev)return null
      history.replaceState(null,'',location.pathname+location.search+'#login')
      wanted.current=null
      setEntry('login')
      return null
    })
  },[])
  useEffect(()=>{setUnauthorizedHandler(expire);return()=>setUnauthorizedHandler(null)},[expire])
  useEffect(()=>{const onHash=()=>{setInvite(takeInvite());setEntry(parseEntry())};window.addEventListener('hashchange',onHash);return()=>window.removeEventListener('hashchange',onHash)},[])
  // Sign-in leaves the #login/#register screen behind (replace, so Back does
  // not return to a sign-in form); sign-out drops the CSRF token, and the next
  // account starts on the overview.
  const signIn=(v:AuthState)=>{setCSRF(v.csrf_token);if(entry==='login'||entry==='register'){history.replaceState(null,'',location.pathname+location.search+'#'+pathOf(wanted.current||{view:'overview'}));setEntry('landing')};setAuth(v)}
  const closeInvite=useCallback(()=>{sessionStorage.removeItem(INVITE_KEY);setInvite('')},[])
  // Someone who could not be signed out has to know it.
  const logout=async()=>{try{await api('/api/v1/auth/logout',{method:'POST'})}catch(e){if((e as ApiError).status!==401){toast.error(e);return}};setCSRF('');location.hash='';wanted.current=null;setEntry('landing');setAuth(null)}
  if(loading)return <div className="center"><Loading/></div>
  // Signed-in users can still open '#mcp' / '#skill' (e.g. from the account
  // menu, which opens a new tab): show the public page, not the console.
  if(entry==='mcp')return <McpPage dark={dark} toggleTheme={toggleTheme}/>
  if(entry==='skill')return <SkillPage dark={dark} toggleTheme={toggleTheme}/>
  if(auth)return <Console auth={auth} version={authCfg?.version} invite={invite} onInviteClosed={closeInvite} onAccount={updateAccount} onExpired={expire} onSignOut={()=>void logout()} dark={dark} toggleTheme={toggleTheme}/>
  return entry==='login'
    ?<Login invited={!!invite} onLogin={signIn} onBack={()=>{location.hash='';setEntry('landing')}} onRegister={()=>{location.hash='register';setEntry('register')}} cfg={authCfg} dark={dark} toggleTheme={toggleTheme}/>
    :entry==='register'
    ?<Register onLogin={signIn} onBack={()=>{location.hash='login';setEntry('login')}} cfg={authCfg} dark={dark} toggleTheme={toggleTheme}/>
    :<Landing onSignIn={()=>{location.hash='login';setEntry('login')}} dark={dark} toggleTheme={toggleTheme}/>
}
