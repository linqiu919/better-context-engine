import { createContext, useContext, useEffect, useState } from 'react'

export type ThemeMode='light'|'dark'|'system'

const KEY='bce-theme'
const system=window.matchMedia('(prefers-color-scheme: dark)')

// useThemeMode holds the chosen mode and whether it is dark now; "system"
// changes along with the device.
export function useThemeMode(){
  const [mode,setMode]=useState<ThemeMode>(()=>{const saved=localStorage.getItem(KEY);return saved==='dark'||saved==='system'?saved:'light'})
  const [deviceDark,setDeviceDark]=useState(system.matches)
  useEffect(()=>{
    const follow=()=>setDeviceDark(system.matches)
    system.addEventListener('change',follow)
    return()=>system.removeEventListener('change',follow)
  },[])
  useEffect(()=>localStorage.setItem(KEY,mode),[mode])
  return {mode,setMode,dark:mode==='system'?deviceDark:mode==='dark'}
}

export const ThemeContext=createContext<{mode:ThemeMode;setMode:(mode:ThemeMode)=>void}>({mode:'light',setMode:()=>{}})
export const useTheme=()=>useContext(ThemeContext)
