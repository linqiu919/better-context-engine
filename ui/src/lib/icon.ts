// companyIcon scales an uploaded picture to the small square PNG the server
// stores. The setting is read on every search, so it has to stay under 64 KB;
// a picture that does not fit at 128px is tried once more at 96px.
export const ICON_TYPES='image/png,image/jpeg,image/webp,image/svg+xml'
const MAX_FILE=5<<20,MAX_STORED=64<<10

export async function companyIcon(file:File):Promise<string>{
  if(!ICON_TYPES.split(',').includes(file.type))throw new Error('Only PNG, JPG, SVG and WebP images are supported.')
  if(file.size>MAX_FILE)throw new Error('The image exceeds 5 MB. Choose a smaller file.')
  const source=await new Promise<string>((resolve,reject)=>{
    const reader=new FileReader()
    reader.onload=()=>resolve(String(reader.result))
    reader.onerror=()=>reject(new Error('The image could not be read. Choose another file.'))
    reader.readAsDataURL(file)
  })
  const image=await new Promise<HTMLImageElement>((resolve,reject)=>{
    const img=new Image()
    img.onload=()=>resolve(img)
    img.onerror=()=>reject(new Error('The image could not be read. Choose another file.'))
    img.src=source
  })
  for(const size of [128,96]){
    const canvas=document.createElement('canvas')
    canvas.width=canvas.height=size
    // An SVG without a size of its own reports 0 in some browsers.
    const w=image.naturalWidth||size,h=image.naturalHeight||size,k=size/Math.max(w,h)
    canvas.getContext('2d')?.drawImage(image,(size-w*k)/2,(size-h*k)/2,w*k,h*k)
    const png=canvas.toDataURL('image/png')
    if(png.length<=MAX_STORED)return png
  }
  throw new Error('The image has too much detail to be used as an icon. Choose a simpler one.')
}
