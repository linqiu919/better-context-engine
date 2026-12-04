import React from 'react'
import { createRoot } from 'react-dom/client'
import App from './App'
import './styles.css'
import { LocaleProvider } from './i18n'
import { ErrorBoundary } from './components/ErrorBoundary'

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <LocaleProvider><App /></LocaleProvider>
    </ErrorBoundary>
  </React.StrictMode>,
)
