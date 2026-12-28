// Shared recharts styling: bare axes (no lines/ticks, 10px labels) and the
// themed tooltip card used by every console chart.
export const chartAxis={tickLine:false,axisLine:false,tick:{fontSize:10}}
// Axis sizes are plain numbers in recharts; follow the page scale.
export const chartPx=(px:number)=>Math.round(px*parseFloat(getComputedStyle(document.documentElement).fontSize)/16)
// recharts puts labels 8px below the axis (6px tick + 2px margin); scale that gap.
export const chartXAxis=()=>({...chartAxis,height:chartPx(30),tickMargin:chartPx(8)-6})
export const chartTooltip={
  contentStyle:{background:'var(--surface)',border:'1px solid var(--line)',borderRadius:'.5rem',fontSize:'.6875rem',padding:'.375rem .625rem'},
  itemStyle:{color:'var(--text)'},
  labelStyle:{color:'var(--muted)'},
}
