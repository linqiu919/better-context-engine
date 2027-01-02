import dsh from '../assets/clients/dsh.png'
import enso from '../assets/clients/enso.png'
import kettu from '../assets/clients/kettu.png'
import paseo from '../assets/clients/paseo.png'
import pidesktop from '../assets/clients/pidesktop.png'
import { useSite } from '../components/Site'
import { ClaudeMark, CodexMark, CursorMark, VSCodeMark, ZedMark } from '../components/ToolMarks'
import { ChevronRight } from '../icons'
import { useI18n } from '../i18n'

// Tools that connect over MCP, and clients with a plugin of their own along with
// where it is installed from.
const TOOLS=[['Claude Code',ClaudeMark],['Codex',CodexMark],['Cursor',CursorMark],['VS Code',VSCodeMark],['Zed',ZedMark]] as const
const CLIENTS=[
  ['DeepSeek Harness',dsh,'https://www.npmjs.com/package/dsh-bce'],
  ['EnsoCode',enso,'https://github.com/linqiu919/bce-plugins/tree/main/enso'],
  ['Paseo',paseo,'https://paseo.sh/plugins'],
  ['PI-Desktop',pidesktop,'https://plugins.aiuo.net/plugins/dsh.bce'],
  ['Kettu',kettu,'https://kettu.sh/marketplace/@linqiu/dsh-bce'],
] as const
const external={target:'_blank',rel:'noopener noreferrer'}
const n=(i:number)=>({'--i':i}) as React.CSSProperties

// HomeTools: the tools a team already has, all of which get the same rules and
// memories. The plugins are left out where the site does not link to them.
export function HomeTools(){
  const {t}=useI18n()
  const {ecosystem_url}=useSite()
  return <section className="home-section home-tools">
    <h2 data-reveal>{t('Keep your tools, share one set of rules and memories')}</h2>
    <p className="home-lead" data-reveal>{t('Everyone keeps the coding tool they prefer. Once it is connected, it reads what the team maintains in BCE.')}</p>
    <ul className="home-clients" data-reveal>
      {TOOLS.map(([name,Mark],i)=><li key={name} style={n(i)}><a href="#mcp"><i><Mark/></i><span>{name}</span></a></li>)}
      {ecosystem_url&&CLIENTS.map(([name,src,href],i)=><li key={name} style={n(i+TOOLS.length)}><a href={href} {...external}><img src={src} alt="" width="48" height="48" draggable={false}/><span>{name}</span></a></li>)}
    </ul>
    {ecosystem_url&&<p className="home-clients-more"><a href={ecosystem_url} {...external}>{t('All plugins and how to install them')}<ChevronRight size={14}/></a></p>}
  </section>
}
