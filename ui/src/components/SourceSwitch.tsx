import { useI18n } from '../i18n'
import type { ProjectRow } from '../types'
import { isManaged } from '../lib/projects'
import { Segmented } from './Segmented'

export type Source='all'|'mcp'|'managed'
export const fromSource=(p:ProjectRow,source:Source)=>source==='all'||(source==='managed')===isManaged(p)

// SourceSwitch narrows a project list to what clients uploaded or to the cloud
// projects.
export function SourceSwitch({source,onChange}:{source:Source;onChange:(v:Source)=>void}){
  const {t}=useI18n()
  return <Segmented large value={source} onChange={onChange} label={t('Project source')} options={[['all',t('All')],['mcp','MCP'],['managed',t('Cloud')]] as const}/>
}
