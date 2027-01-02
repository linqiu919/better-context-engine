import { forwardRef, type ComponentProps } from 'react'
import { Button as GeistButton } from '@geist-ui/core'

type Props=ComponentProps<typeof GeistButton>
// Button is the button of Geist with its look named in the class, so that
// styles.css decides how each kind looks: main (type "secondary"), plain,
// danger and quiet (ghost).
export const Button=forwardRef<HTMLButtonElement,Props>(({className='',type='default',ghost=false,...rest},ref)=>{
  const danger=type==='error'
  const look=danger?(ghost?'danger quiet':'danger'):ghost||type==='abort'?'quiet':type==='secondary'?'main':'plain'
  return <GeistButton {...rest as any} ref={ref} type={type} ghost={ghost} effect={false} className={`ui-btn ${look} ${className}`.trim()}/>
})
