import { useI18n } from '../i18n'

// One purpose: what it is for, something a user would say, and the tools or
// commands behind it as [name, what it does].
export type ToolGroupDoc={title:string;about:string;sample?:string;tools:[string,string][]}

// ToolGroups lists the tools of the MCP page and the commands of the Skill
// page by purpose. Parameters are left to the documentation.
export function ToolGroups({groups}:{groups:ToolGroupDoc[]}){
  const {t}=useI18n()
  return <div className="tool-sets">
    {groups.map(({title,about,sample,tools})=><section className="tool-set" key={title}>
      <header><h3>{t(title)}</h3><p>{t(about)}</p>{sample&&<q>{t(sample)}</q>}</header>
      <dl>{tools.map(([name,desc])=><div key={name}><dt><code>{name}</code></dt><dd>{t(desc)}</dd></div>)}</dl>
    </section>)}
  </div>
}
