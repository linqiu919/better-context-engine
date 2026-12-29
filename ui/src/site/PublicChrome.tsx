import { BrandLogo } from '../BrandLogo'
import { GITHUB_URL } from '../nav'
import { GitHubMark } from '../components/ToolMarks'
import { CompanyLockup, useCompany } from '../components/Company'

// PublicNav is the floating glass top bar shared by the landing, bce-tool and
// sign-in/registration screens: brand button on the left (its action differs
// per screen) followed by the operator's own name and icon when configured,
// the caller's action buttons on the right.
export function PublicNav({scrolled,onBrand,brandLabel,children}:{scrolled:boolean;onBrand:()=>void;brandLabel:string;children:React.ReactNode}){
  const company=useCompany()
  return <header className={`landing-nav ${scrolled?'scrolled':''}`}>
    <div className="landing-brands"><button className="landing-brand landing-brand-btn" type="button" onClick={onBrand} aria-label={brandLabel}><BrandLogo size={22}/><div className="landing-brand-text"><strong>BCE</strong><small>BETTER CONTEXT ENGINE</small></div></button><CompanyLockup name={company.name} icon={company.icon}/></div>
    <div className="landing-nav-actions">{children}</div>
  </header>
}

// SiteFooter closes the landing and bce-tool pages with the brand line; the
// landing page also shows the GitHub repository link.
export function SiteFooter({github=false}:{github?:boolean}){
  return <footer className="landing-footer">
    <div className="landing-brand"><BrandLogo size={18}/><strong>BCE</strong></div>
    <div className="landing-footer-end">
      <small>BETTER CONTEXT ENGINE</small>
      {github&&<a className="icon-button" href={GITHUB_URL} target="_blank" rel="noopener noreferrer" aria-label="GitHub" title="GitHub"><GitHubMark/></a>}
    </div>
  </footer>
}
