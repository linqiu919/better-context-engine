// Small moving pictures beside the groups of abilities, one idea each.

// Lines of a repository; a few of them light up in turn.
const LINES=[[0,64,76,30],[10,40,58,52],[10,70,88,24],[0,50,62,44],[10,34,52,66]]
export function CodeFigure(){
  return <svg className="home-figure fig-code" viewBox="0 0 128 64" aria-hidden="true">
    {LINES.map(([x,w,x2,w2],i)=><g key={i} style={{'--i':i} as React.CSSProperties}><rect x={x} y={4+i*13} width={w} height="5" rx="2.5"/><rect x={x2} y={4+i*13} width={w2} height="5" rx="2.5"/></g>)}
  </svg>
}

// Sheets of the levels, laid over each other and lifted one after another.
export function RulesFigure(){
  return <svg className="home-figure fig-rules" viewBox="0 0 128 64" aria-hidden="true">
    {[0,1,2].map(i=><g key={i} style={{'--i':i} as React.CSSProperties}><rect x={2+i*22} y={4+i*9} width="74" height="36" rx="7"/><path d={`M${12+i*22} ${15+i*9}h34M${12+i*22} ${24+i*9}h20`}/></g>)}
  </svg>
}

// People of a team, and what one of them knows on its way to the others.
export function TeamFigure(){
  return <svg className="home-figure fig-team" viewBox="0 0 128 64" aria-hidden="true">
    <path d="M14 46C34 46 42 16 64 16S94 46 114 46"/>
    <path className="run" pathLength="1" d="M14 46C34 46 42 16 64 16S94 46 114 46"/>
    {[[14,46],[64,16],[114,46]].map(([x,y],i)=><circle key={i} cx={x} cy={y} r="10" style={{'--i':i} as React.CSSProperties}/>)}
  </svg>
}
