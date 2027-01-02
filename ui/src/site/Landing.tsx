import { useEffect, useRef, useState } from 'react'
import { Button } from '../components/Button'
import { ArrowUp, Copy } from '../icons'
import { useI18n } from '../i18n'
import { prefersReducedMotion } from '../lib/motion'
import { LangThemeSwitch } from '../components/LangThemeSwitch'
import { EcosystemLink, PageLinks } from '../components/Site'
import { ToolGroup } from '../components/ToolGroup'
import { TextSwap } from '../components/TextSwap'
import { useGlide } from '../hooks/useGlide'
import { useCopy } from '../hooks/useCopy'
import { CodeFigure, RulesFigure, TeamFigure } from './HomeFigures'
import { HomeHero, HomeVersus } from './HomeHero'
import { HomeTools } from './HomeTools'
import { McpConfigPanel } from './McpConfigPanel'
import { PublicNav, SiteFooter } from './PublicChrome'
import { siteBaseUrl } from './mcpConfig'

const skillSnippet = `# 1 · environment
export BCE_BASE_URL="${siteBaseUrl()}"
export BCE_TOKEN="bce_..."

# 2 · save skills/bce/SKILL.md into your agent's skills folder

# 3 · the agent then searches in one-shot mode
npx -y bce-tool --base-url "$BCE_BASE_URL" \\
  --token "$BCE_TOKEN" --search "where is login rate limiting handled"`

// What the product does, in words alone: a group, then a name and a sentence
// for each ability.
const abilities:[string,() => JSX.Element,[string,string][]][]=[
  ['Rules and memories',RulesFigure,[
    ['Four levels of rules','Rules are set for the company, a team, a project or yourself. An agent receives only those that fit the files and the subject of its task.'],
    ['Published by those responsible','Rules that agents propose for a team or the company are drafts until somebody with the permission publishes them.'],
    ['Memories tied to the code','Agents record decisions, pitfalls and processes together with the code they are about. When that code changes, the memory says so.'],
    ['Confirmed by people','Memories are private at first. Processes and commands need your confirmation, and a team can review what is shared with it.'],
  ]],
  ['Team and company',TeamFigure,[
    ['Team space','Members share repositories, tokens, rules and memories, each with a role of their own.'],
    ['Company sign-in','Connect the login service your company already has, and make it the only way in if you need to.'],
    ['Offboarding','When somebody leaves, disable the account, hand over their teams and cloud projects, and revoke the team tokens they made.'],
    ['Activity log','Changes to rules, team memories, members and settings are recorded, with who made them and when.'],
  ]],
  ['Code search',CodeFigure,[
    ['Current as soon as you save','The index follows your changes, and only changed files are uploaded.'],
    ['Each branch on its own','Branches and worktrees are indexed separately, so results always match the code you have checked out.'],
    ['Questions about the whole project','Ask how a project is put together, and the answer covers its entry points and main modules.'],
    ['Prompt enhancement','Prompt enhancement adds the code, rules and memories to your request, along with a way to check the result.'],
  ]],
]

// Public landing page (signed-out default): what BCE adds to a harness, the
// abilities as text, and how to connect.
export function Landing({onSignIn,dark,toggleTheme}:{onSignIn:()=>void;dark:boolean;toggleTheme:()=>void}){
  const {t}=useI18n()
  const [scrolled,setScrolled]=useState(false),[showTop,setShowTop]=useState(false)
  const [entry,setEntry]=useState<'mcp'|'skill'>('mcp')
  const [skillCopied,copySkill]=useCopy()
  const pageRef=useRef<HTMLDivElement>(null)
  const entryTabs=useGlide<HTMLDivElement>('button',[entry],{hover:false})
  // Rows reveal once, when they enter the lower part of the viewport.
  useEffect(()=>{
    const root=pageRef.current
    if(!root)return
    const io=new IntersectionObserver(entries=>entries.forEach(e=>{
      if(!e.isIntersecting)return
      e.target.setAttribute('data-seen','');io.unobserve(e.target)
    }),{root,rootMargin:'0px 0px -12% 0px'})
    root.querySelectorAll('[data-reveal]:not([data-seen])').forEach(el=>io.observe(el))
    return()=>io.disconnect()
  },[])
  // Anchor scroll stays inside the landing scroll container; location.hash is
  // reserved for login/landing routing, so sections are reached by id.
  const behavior=()=>prefersReducedMotion()?'auto':'smooth' as const
  const scrollToTop=()=>pageRef.current?.scrollTo({top:0,behavior:behavior()})
  return <div className="landing-page" ref={pageRef} onScroll={e=>{const top=e.currentTarget.scrollTop;setScrolled(top>8);setShowTop(top>560)}}>
    <PublicNav scrolled={scrolled} onBrand={scrollToTop} brandLabel={t('Back to top')}>
      <ToolGroup>
        <PageLinks/>
        <EcosystemLink/>
        <LangThemeSwitch dark={dark} toggleTheme={toggleTheme}/>
      </ToolGroup>
      <Button auto scale={0.75} type="secondary" onClick={onSignIn}>{t('Get started')}</Button>
    </PublicNav>
    <main>
      <HomeHero>
        <div className="home-cta"><Button auto type="secondary" onClick={onSignIn}>{t('Get started')}</Button><Button auto className="home-more" onClick={()=>document.getElementById('start')?.scrollIntoView({behavior:behavior()})}>{t('See how to connect')}</Button></div>
      </HomeHero>

      <section className="home-section">
        <h2 data-reveal>{t('The harness acts, BCE supplies the context')}</h2>
        <HomeVersus/>
      </section>

      <section className="home-section">
        <h2 data-reveal>{t('Rules and memories, kept by the whole team')}</h2>
        {abilities.map(([group,Figure,items])=><div className="home-group" key={group} data-reveal>
          <div><h3>{t(group)}</h3><Figure/></div>
          <dl>{items.map(([name,text])=><div key={name}><dt>{t(name)}</dt><dd>{t(text)}</dd></div>)}</dl>
        </div>)}
      </section>

      <HomeTools/>

      <section className="home-section" id="start">
        <h2 data-reveal>{t('Connected in three steps')}</h2>
        <p className="home-lead" data-reveal>{t('Hosted in our cloud, ready in minutes — or privately deployed when code must stay in.')}</p>
        <div className="home-start" data-reveal>
          <ol className="start-steps">
            <li><h3>{t('Generate a token')}</h3><p>{t('Create your personal BCE token in account settings.')}</p></li>
            <li><h3>{t('Connect your agent')}</h3><p>{t('Add the MCP configuration, or save the SKILL.md into your agent’s skills folder.')}</p></li>
            <li><h3>{t('Search from your editor')}</h3><p>{t('The first search uploads and indexes the project automatically.')}</p></li>
          </ol>
          <div className="entry-col">
            <div className="tab-switch entry-tabs glide" role="tablist" aria-label={t('Connection method')} ref={entryTabs.ref}>
              {entryTabs.layer}
              <button type="button" role="tab" aria-selected={entry==='mcp'} className={entry==='mcp'?'active':''} onClick={()=>setEntry('mcp')}>MCP</button>
              <button type="button" role="tab" aria-selected={entry==='skill'} className={entry==='skill'?'active':''} onClick={()=>setEntry('skill')}>Agent Skill</button>
            </div>
            {entry==='mcp'
              ?<McpConfigPanel/>
              :<div className="mcp-panel"><div className="win-chrome"><i/><i/><i/><span>shell</span><Button auto scale={0.55} icon={<Copy/>} onClick={()=>copySkill(skillSnippet)}><TextSwap text={skillCopied?t('Copied'):t('Copy')}/></Button></div><pre><code>{skillSnippet}</code></pre></div>}
            <p className="install-note">{entry==='mcp'
              ?<>{t('Full client list and options on the')} <button type="button" className="inline-link" onClick={()=>{location.hash='mcp'}}>{t('bce-tool page')}</button>{t('.')}</>
              :<>{t('SKILL.md download and one-message install on the')} <button type="button" className="inline-link" onClick={()=>{location.hash='skill'}}>{t('Agent Skill page')}</button>{t('.')}</>}</p>
          </div>
        </div>
      </section>
      <SiteFooter/>
    </main>
    <button type="button" className={`back-top ${showTop?'show':''}`} aria-label={t('Back to top')} onClick={scrollToTop}><ArrowUp size={16}/></button>
  </div>
}
