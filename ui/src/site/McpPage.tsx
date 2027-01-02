import { useState } from 'react'
import { Button } from '../components/Button'
import { ArrowDown } from '../icons'
import { useI18n } from '../i18n'
import { prefersReducedMotion } from '../lib/motion'
import { LangThemeSwitch } from '../components/LangThemeSwitch'
import { ToolGroup } from '../components/ToolGroup'
import { EcosystemLink } from '../components/Site'
import { McpConfigPanel } from './McpConfigPanel'
import { ToolGroups, type ToolGroupDoc } from './ToolGroups'
import { PublicNav, SiteFooter } from './PublicChrome'
import { siteBaseUrl } from './mcpConfig'

// The tools of bce-tool by purpose, as its tools/list gives them.
const toolGroups:ToolGroupDoc[]=[
  {title:'Code search',about:'Ask in natural language and get the relevant code with its location, along with the rules and memories that match.',sample:'Where is user authentication handled?',tools:[
    ['search_context','Search the code of the current project.'],
    ['delete_branch_index','Delete the index of a finished branch to free storage. Local code and Git branches stay as they are, and long-lived branches are protected.'],
  ]},
  {title:'Rules and memory',about:'Agents read the rules and memories that apply before they change code, and keep them up to date as the user says.',sample:'Save this as a project rule: every API error uses the same format.',tools:[
    ['load_rules','Read the development rules and project memories that go with the task and the files to change.'],
    ['save_rule','Create, change or turn off a rule. Rules of a team or the company are saved as drafts and published in the console by someone with permission.'],
    ['save_memory','Save, update or archive a memory. Processes, and anything with a command or a web address, are used only after confirmation.'],
  ]},
  {title:'Prompt enhancement',about:'Turns a short request into a complete prompt, based on the code and the recent conversation.',sample:'Write “fix the login failure” up as a complete prompt.',tools:[
    ['enhance_prompt','Rewrite the request and add the relevant files and locations.'],
  ]},
]

// Public bce-tool page ('#mcp'): the companion MCP server's story — its tools
// by purpose, the engineering traits, and install/config. Shares the
// landing's bar, colors and headings.
export function McpPage({dark,toggleTheme}:{dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  const [scrolled,setScrolled]=useState(false)
  const goHome=()=>{location.hash=''}
  const goLogin=()=>{location.hash='login'}
  const goSkill=()=>{location.hash='skill'}
  const scrollToInstall=()=>{document.getElementById('mcp-install')?.scrollIntoView({behavior:prefersReducedMotion()?'auto':'smooth'})}
  const features:[string,string][]=[
    ['Incremental indexing','Unchanged files are skipped via mtime caching; only new and modified content is uploaded.'],
    ['50+ languages','Source files in over fifty languages and file types are recognized and indexed.'],
    ['Multi-encoding','UTF-8, GBK, GB18030 and Windows-1252 files are read correctly.'],
    ['Adaptive uploads','An AIMD algorithm tunes concurrency and timeout from runtime metrics.'],
    ['Parallel scanning','Multi-threaded file scanning keeps large projects fast.'],
    ['Smart exclusions','Respects .gitignore, .bceignore and common ignore patterns.'],
  ]
  return <div className="mcp-page" onScroll={e=>setScrolled(e.currentTarget.scrollTop>24)}>
    <PublicNav scrolled={scrolled} onBrand={goHome} brandLabel={t('Back to home')}>
      <ToolGroup><EcosystemLink/><LangThemeSwitch dark={dark} toggleTheme={toggleTheme}/></ToolGroup>
      <Button auto scale={0.75} type="secondary" onClick={goLogin}>{t('Get started')}</Button>
    </PublicNav>
    <main className="mcp-main">
      <section className="mcp-hero">
        <span className="hero-eyebrow"><i/>{t('MCP server · Written in Rust')}</span>
        <h1>bce-tool</h1>
        <p>{t('The purpose-built MCP client for the BCE engine.')}</p>
        <div className="landing-cta"><Button auto type="secondary" className="brand-btn" onClick={goLogin}>{t('Get started')}</Button><button type="button" className="ghost-link" onClick={scrollToInstall}>{t('View configuration')}<ArrowDown size={13}/></button></div>
        <div className="spec-strip" aria-hidden="true">
          <span><em>PROTOCOL</em>MCP · stdio</span>
          <span><em>RUNTIME</em>Rust</span>
          <span><em>PACKAGE</em>npx</span>
          <span><em>PLATFORMS</em>Win · macOS · Linux</span>
        </div>
      </section>
      <section className="mcp-section">
        <span className="section-eyebrow">{t('How it works')}</span>
        <h2>{t('Between your editor and the engine')}</h2>
        <p className="section-lead">{t('The BCE engine’s own MCP client: fluent in checkpoints, incremental uploads and the retrieval protocol — ready out of the box.')}</p>
        <div className="flow-diagram" aria-hidden="true">
          <div className="flow-node"><strong>{t('AI coding tool')}</strong><small>Cursor · Claude Code · Codex · Zed</small></div>
          <div className="flow-link"><span>MCP · stdio</span><i/></div>
          <div className="flow-node flow-node-core"><strong>bce-tool</strong><small>{t('purpose-built for BCE')}</small></div>
          <div className="flow-link"><span>HTTPS</span><i/></div>
          <div className="flow-node"><strong>{t('BCE service')}</strong><small>{t('search, rules & memory')}</small></div>
        </div>
      </section>
      <section className="mcp-section">
        <span className="section-eyebrow">{t('MCP tools')}</span>
        <h2>{t('Code search, rules and memory')}</h2>
        <p className="section-lead">{t('Agents choose the tool that fits the task, so users do not need to name one.')}</p>
        <ToolGroups groups={toolGroups}/>
        <p className="install-note">{t('Rule and memory tools require a bce-tool version later than 0.0.13. They are not listed when the feature is turned off in the console.')}</p>
        <p className="install-note">{t('Administrators can also connect an agent to /mcp on this server to manage the models and search settings, with an access token created for that purpose.')}</p>
      </section>
      <section className="mcp-section">
        <span className="section-eyebrow">{t('Engineering')}</span>
        <h2>{t('Built for large codebases')}</h2>
        <div className="feat-list">
          {features.map(([title,desc])=><div className="feat-item" key={title}><strong>{t(title)}</strong><p>{t(desc)}</p></div>)}
        </div>
      </section>
      <section className="mcp-section" id="mcp-install">
        <span className="section-eyebrow">{t('Install')}</span>
        <h2>{t('One command to run')}</h2>
        <div className="term-panel">
          <div className="win-chrome"><i/><i/><i/><span>terminal</span></div>
          <pre><code><span className="term-prompt">$ npx bce-tool --base-url {siteBaseUrl()} --token bce_...</span>{'\n'}<span className="term-ok">✓</span> <span className="term-out">project indexed</span>{'\n'}<span className="term-ok">✓</span> <span className="term-out">watching for changes (mtime cache)</span>{'\n'}<span className="term-ok">✓</span> <span className="term-out">MCP server ready · stdio</span></code></pre>
        </div>
        <McpConfigPanel/>
        <p className="install-note">{t('Windows, macOS and Linux, x64 and ARM64. Also works with Codex CLI, Claude Desktop, Claude Code and OpenCode.')}</p>
        <p className="install-note">{t('No MCP? Install BCE as an')} <button type="button" className="inline-link" onClick={goSkill}>{t('Agent Skill')}</button> {t('instead.')}</p>
      </section>
      <section className="mcp-section mcp-end">
        <h2>{t('Let your tools read the codebase.')}</h2>
        <Button auto type="secondary" className="brand-btn" onClick={goLogin}>{t('Get started')}</Button>
      </section>
      <SiteFooter/>
    </main>
  </div>
}

