import React from 'react'
import ReactDOM from 'react-dom'
import { CssBaseline, GeistProvider } from '@geist-ui/core'
import App from './App'
import './styles.css'
import { LocaleProvider } from './i18n'
import { ErrorBoundary } from './components/ErrorBoundary'

ReactDOM.render(
  <React.StrictMode>
    <GeistProvider>
      <CssBaseline />
      <ErrorBoundary>
        <LocaleProvider><App /></LocaleProvider>
      </ErrorBoundary>
    </GeistProvider>
  </React.StrictMode>, document.getElementById('root'),
)
