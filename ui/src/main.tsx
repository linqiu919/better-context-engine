import React, { useEffect, useState } from 'react'
import ReactDOM from 'react-dom'
import { CssBaseline, GeistProvider, Themes } from '@geist-ui/core'
import App from './App'
import './styles.css'
import { LocaleProvider } from './i18n'
import { ErrorBoundary } from './components/ErrorBoundary'
import { CompanyProvider } from './components/Company'

// Geist sizes its controls in this unit; rem lets them scale with the page.
const layout = { unit: '1rem' }
// The dark palette repeats the dark tokens in styles.css: Geist computes
// colors in script, so it cannot take CSS variables.
const themes = [
  Themes.createFromLight({ type: 'bce-light', layout }),
  Themes.createFromDark({ type: 'bce-dark', layout, palette: {
    background: '#141414', foreground: '#ededed',
    accents_1: '#1c1c1c', accents_2: '#383838', accents_3: '#6b6b6b', accents_4: '#808080',
    accents_5: '#a3a3a3', accents_6: '#a3a3a3', accents_7: '#ededed', accents_8: '#ededed',
    error: '#f05252',
  } }),
]

// Root owns the theme choice so Geist controls and the CSS tokens switch together.
function Root() {
  const [dark, setDark] = useState(() => localStorage.getItem('bce-theme') === 'dark')
  useEffect(() => {
    const value = dark ? 'dark' : 'light'
    document.documentElement.dataset.theme = value
    localStorage.setItem('bce-theme', value)
  }, [dark])
  return <GeistProvider themes={themes} themeType={dark ? 'bce-dark' : 'bce-light'}>
    <CssBaseline />
    <ErrorBoundary>
      <LocaleProvider><CompanyProvider><App dark={dark} toggleTheme={() => setDark(v => !v)} /></CompanyProvider></LocaleProvider>
    </ErrorBoundary>
  </GeistProvider>
}

ReactDOM.render(<React.StrictMode><Root /></React.StrictMode>, document.getElementById('root'))
