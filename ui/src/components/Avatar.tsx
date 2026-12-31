import type { User } from '../types'

// The characters in public/avatars (Softfolk, CC0) and the tint behind each.
// The server names them too (internal/httpapi/avatars.go).
export const CHARACTERS:Record<string,string>={
  kai:'#dbe6fb',mio:'#fbe0e4',aoi:'#d8f0e6',ren:'#fdebc8',noa:'#e8e0fa',mira:'#d6eef5',sora:'#fbe0e4',lumi:'#fdebc8',sota:'#d8f0e6',
  aster:'#d6eef5',pax:'#e8e0fa',juno:'#dbe6fb','moon-cat':'#fdebc8','comet-shiba':'#d6eef5','cloud-bunny':'#e8e0fa','ember-fox':'#d8f0e6','rain-frog':'#fbe0e4','star-duck':'#dbe6fb',
}
export const characterOf=(url?:string)=>{const name=/^\/avatars\/([a-z-]+)\.png$/.exec(url||'')?.[1];return name&&CHARACTERS[name]?name:undefined}
export const Character=({name,className=''}:{name:string;className?:string})=><span className={`avatar character ${className}`} style={{backgroundColor:CHARACTERS[name],backgroundImage:`url(/avatars/${name}.png)`}}/>

// Avatar shows the account's picture, or its initials without one.
export function Avatar({user,large}:{user:Pick<User,'username'|'avatar_url'>;large?:boolean}){
  const name=characterOf(user.avatar_url),size=large?'large':''
  if(name)return <Character name={name} className={size}/>
  return <span className={`avatar ${size}`}>{user.avatar_url?<img src={user.avatar_url} alt=""/>:user.username.slice(0,2).toUpperCase()}</span>
}
