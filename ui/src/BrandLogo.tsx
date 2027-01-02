// BrandLogo is the tab icon itself, so the page and the browser tab always show
// the same mark. The size is in rem, like every other size of the layout.
export function BrandLogo({size=24}:{size?:number}){
  return <img className="brand-logo" src="/favicon.svg" alt="" draggable={false} style={{width:`${size/16}rem`,height:`${size/16}rem`}}/>
}
