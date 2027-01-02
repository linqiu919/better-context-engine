import { BrandLogo } from '../BrandLogo'
import { useI18n } from '../i18n'
import { CompanyLockup, useSite } from '../components/Site'

// PublicNav is the top bar shared by the landing, bce-tool and
// sign-in/registration screens: brand button on the left (its action differs
// per screen) followed by the operator's own name and icon when configured,
// the caller's action buttons on the right.
export function PublicNav({scrolled,onBrand,brandLabel,children}:{scrolled:boolean;onBrand:()=>void;brandLabel:string;children:React.ReactNode}){
  const site=useSite()
  return <header className={`landing-nav ${scrolled?'scrolled':''}`}>
    <div className="landing-brands"><button className="landing-brand landing-brand-btn" type="button" onClick={onBrand} aria-label={brandLabel}><BrandLogo size={28}/><div className="landing-brand-text"><strong>BCE</strong><small>BETTER CONTEXT EVERYWHERE</small></div></button><CompanyLockup name={site.company_name} icon={site.company_icon}/></div>
    <div className="landing-nav-actions">{children}</div>
  </header>
}

// SiteFooter closes the public pages with the brand line and the operator's
// links; those that are not set stay out.
export function SiteFooter(){
  const {t}=useI18n()
  const {github_url,docs_url,ecosystem_url,nav_mcp,nav_skill}=useSite()
  const links:[string,string,boolean][]=[
    [docs_url,t('Documentation'),true],[nav_mcp?'#mcp':'','MCP',false],[nav_skill?'#skill':'','Agent Skill',false],
    [ecosystem_url,t('Ecosystem plugins'),true],[github_url,'GitHub',true],
  ]
  return <footer className="landing-footer">
    <div className="landing-brand"><BrandLogo size={22}/><strong>BCE</strong><small>BETTER CONTEXT EVERYWHERE</small></div>
    <nav>{links.filter(l=>l[0]).map(([href,name,external])=><a key={name} href={href} {...(external?{target:'_blank',rel:'noopener noreferrer'}:{})}>{name}</a>)}</nav>
  </footer>
}
