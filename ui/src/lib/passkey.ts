// The server speaks base64url JSON, the browser ArrayBuffers. The browser's own
// converters (parseCreationOptionsFromJSON, toJSON) are missing from versions
// still in use, so the few fields are converted here.
type Descriptor={id:string;type:'public-key';transports?:AuthenticatorTransport[]}
export type CreationOptions={publicKey:Omit<PublicKeyCredentialCreationOptions,'challenge'|'user'|'excludeCredentials'>&{challenge:string;user:{id:string;name:string;displayName:string};excludeCredentials?:Descriptor[]}}
export type RequestOptions={publicKey:Omit<PublicKeyCredentialRequestOptions,'challenge'|'allowCredentials'>&{challenge:string}}

function decode(value:string):ArrayBuffer{
  const raw=atob(value.replace(/-/g,'+').replace(/_/g,'/'))
  const out=new Uint8Array(raw.length)
  for(let i=0;i<raw.length;i++)out[i]=raw.charCodeAt(i)
  return out.buffer
}
const encode=(value:ArrayBuffer)=>btoa(String.fromCharCode(...new Uint8Array(value))).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'')

// passkeysUsable: passkeys belong to one address, so the console opened under
// another one cannot offer them.
export const passkeysUsable=(origin?:string)=>!!origin&&origin===location.origin&&!!window.PublicKeyCredential

// createPasskey has the browser make a passkey; the result goes to the server.
export async function createPasskey({publicKey}:CreationOptions){
  const made=await ask(()=>navigator.credentials.create({publicKey:{
    ...publicKey,
    challenge:decode(publicKey.challenge),
    user:{...publicKey.user,id:decode(publicKey.user.id)},
    excludeCredentials:publicKey.excludeCredentials?.map(c=>({...c,id:decode(c.id)})),
  }}))
  const response=made.response as AuthenticatorAttestationResponse
  return {id:made.id,rawId:made.id,type:made.type,response:{
    clientDataJSON:encode(response.clientDataJSON),
    attestationObject:encode(response.attestationObject),
    transports:response.getTransports?.()??[],
  }}
}

// signWithPasskey has the browser sign the challenge with a passkey the user picks.
export async function signWithPasskey({publicKey}:RequestOptions){
  const used=await ask(()=>navigator.credentials.get({publicKey:{...publicKey,challenge:decode(publicKey.challenge)}}))
  const response=used.response as AuthenticatorAssertionResponse
  return {id:used.id,rawId:used.id,type:used.type,response:{
    clientDataJSON:encode(response.clientDataJSON),
    authenticatorData:encode(response.authenticatorData),
    signature:encode(response.signature),
    userHandle:response.userHandle?encode(response.userHandle):undefined,
  }}
}

// ask turns the browser's errors into messages the console translates.
async function ask(request:()=>Promise<Credential|null>):Promise<PublicKeyCredential>{
  try{
    const credential=await request()
    if(credential)return credential as PublicKeyCredential
  }catch(e){
    const name=(e as DOMException).name
    if(name==='InvalidStateError')throw new Error('this device already has a passkey for the account')
    if(name!=='NotAllowedError'&&name!=='AbortError')throw new Error('this browser or device cannot use passkeys')
  }
  throw new Error('the passkey request was cancelled or timed out')
}
