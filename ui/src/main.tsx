import React, { useEffect } from 'react'
import ReactDOM from 'react-dom'
import { CssBaseline, GeistProvider, Themes } from '@geist-ui/core'
import App from './App'
import './styles.css'
import { LocaleProvider } from './i18n'
import { ErrorBoundary } from './components/ErrorBoundary'
import { SiteProvider } from './components/Site'
import { Toasts } from './components/Toasts'
import { ThemeContext, useThemeMode } from './hooks/useTheme'

// Geist sizes its controls in this unit; rem lets them scale with the page.
const layout = { unit: '1rem' }
// The dark palette repeats the dark tokens in styles.css: Geist computes
// colors in script, so it cannot take CSS variables.
const themes = [
  Themes.createFromLight({ type: 'bce-light', layout, palette: {
    foreground: '#1a1a1a',
    accents_1: '#f5f5f5', accents_2: '#dcdcdc', accents_3: '#a6a6a6', accents_4: '#757575',
    border: '#dcdcdc', accents_5: '#1a1a1a', accents_6: '#5e5e5e', accents_7: '#1a1a1a', accents_8: '#1a1a1a',
    error: '#e5303f',
  } }),
  Themes.createFromDark({ type: 'bce-dark', layout, palette: {
    background: '#121212', foreground: '#dedede',
    accents_1: '#1f1f1f', accents_2: '#333', accents_3: '#6b6b6b', accents_4: '#858585',
    border: '#333', accents_5: '#dedede', accents_6: '#9c9c9c', accents_7: '#dedede', accents_8: '#dedede',
    error: '#ff5a67',
  } }),
]

// Root owns the theme choice so Geist controls and the CSS tokens switch together.
function Root() {
  const { mode, setMode, dark } = useThemeMode()
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  }, [dark])
  return <GeistProvider themes={themes} themeType={dark ? 'bce-dark' : 'bce-light'}>
    <CssBaseline />
    <ErrorBoundary>
      <ThemeContext.Provider value={{ mode, setMode }}><LocaleProvider><SiteProvider><App dark={dark} toggleTheme={() => setMode(dark ? 'light' : 'dark')} /></SiteProvider><Toasts /></LocaleProvider></ThemeContext.Provider>
    </ErrorBoundary>
  </GeistProvider>
}

// Dragging out of a dialog, as when selecting text in a field, ends in a click
// on what is behind it, which would close the dialog.
let pressed: EventTarget | null = null
document.addEventListener('pointerdown', e => { pressed = e.target }, true)
document.addEventListener('click', e => {
  if (e.target !== pressed && (e.target as Element).matches('.modal-backdrop, .drawer-backdrop')) e.stopPropagation()
}, true)

ReactDOM.render(<React.StrictMode><Root /></React.StrictMode>, document.getElementById('root'))
