// Run against Vite with Playwright installed (or set BCE_PLAYWRIGHT_MODULE).
// All API requests use fixtures; no saved settings or external models are touched.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
const require=createRequire(import.meta.url)
const {chromium}=require(process.env.BCE_PLAYWRIGHT_MODULE||'playwright')
const browser=await chromium.launch({headless:true})
try{
  const context=await browser.newContext({viewport:{width:1440,height:1000}})
  await context.addInitScript(()=>localStorage.setItem('bce-language','en'))
  const page=await context.newPage()
  page.setDefaultTimeout(8000)
  const errors=[],probes=[],patches=[]
  page.on('pageerror',e=>errors.push(e.message))
  let settings={embedding_provider:'openai-compatible',embedding_url:'https://embed.example/v1',embedding_model:'embed-model',embedding_dimensions:1024,embedding_api_key:'embedding-fixture-key',reranker_enabled:true,reranker_url:'',reranker_api_key:'',reranker_model:'rank-model',reranker_top_k:24,enhancer_provider:'openai-compatible',enhancer_url:'https://chat.example/v1',enhancer_model:'chat-model',enhancer_api_key:'',summary_model:'none',summary_budget:0,enhancer_providers:[],enhancer_reasoning_effort:'',enhancer_reasoning_tokens:1536}
  await page.route('**/api/v1/**',async route=>{
    const request=route.request(),path=new URL(request.url()).pathname
    const body=request.postDataJSON()
    const send=data=>route.fulfill({contentType:'application/json',body:JSON.stringify(data)})
    if(path==='/api/v1/me')return send({user:{id:'admin',username:'fixture-admin',role:'admin'},csrf_token:'fixture-csrf'})
    if(path==='/api/v1/auth/config')return send({registration_enabled:false,linuxdo_enabled:false})
    if(path==='/api/v1/me/announcement')return send({announcement:null})
    if(path==='/api/v1/events')return route.fulfill({contentType:'text/event-stream',body:': fixture\n\n'})
    if(path==='/api/v1/admin/settings/system')return send({registration_enabled:false,smtp_configured:false})
    if(path==='/api/v1/admin/settings/retrieval/test'){
      probes.push(body)
      return send({ok:true,checks:[{name:body.target,model:body.settings[`${body.target}_model`],ok:true,ms:1,detail:'fixture connection OK'}]})
    }
    if(path==='/api/v1/admin/settings/retrieval'){
      if(request.method()==='PATCH'){patches.push(body);settings=body}
      return send(settings)
    }
    return send({})
  })
  await page.goto(`${process.env.BCE_UI_URL||'http://127.0.0.1:5173'}/#infrastructure`)
  const embedding=page.locator('.model-card').filter({has:page.getByRole('heading',{name:'Embedding model',exact:true})})
  const reranker=page.locator('.model-card').filter({has:page.getByRole('heading',{name:'Reranker',exact:true})})
  await reranker.waitFor()
  await embedding.getByRole('button',{name:'Test connection'}).click()
  assert.equal(probes.at(-1).target,'embedding')
  assert.equal(await reranker.locator('textarea').isDisabled(),true)
  assert.match(await reranker.innerText(),/Reuse embedding connection/)
  const rankURL=reranker.getByLabel('Service URL',{exact:true})
  await rankURL.fill('https://rank.example/v1')
  await reranker.locator('textarea').fill('reranker-fixture-key')
  await reranker.getByRole('button',{name:'Test connection'}).click()
  await reranker.getByText('fixture connection OK').waitFor()
  assert.equal(probes.at(-1).target,'reranker')
  assert.equal(probes.at(-1).settings.reranker_url,'https://rank.example/v1')
  assert.equal(probes.at(-1).settings.reranker_api_key,'reranker-fixture-key')
  assert.equal(probes.at(-1).settings.embedding_api_key,'embedding-fixture-key')
  await page.getByRole('button',{name:'Save configuration',exact:true}).click()
  await page.getByText('Configuration saved',{exact:true}).waitFor()
  assert.equal(patches.at(-1).reranker_api_key,'reranker-fixture-key')
  const enabled=reranker.getByRole('checkbox',{name:'Enable reranker'})
  await enabled.uncheck({force:true})
  assert.equal(await reranker.getByRole('button',{name:'Test connection'}).isDisabled(),true)
  await enabled.check({force:true})
  await reranker.getByRole('button',{name:'Show keys'}).click()
  assert.equal(await reranker.locator('textarea').inputValue(),'reranker-fixture-key')
  await rankURL.fill('')
  assert.equal(await reranker.locator('textarea').isDisabled(),true)
  await page.getByRole('button',{name:'Save configuration',exact:true}).click()
  await page.getByText('Configuration saved',{exact:true}).waitFor()
  assert.equal(patches.at(-1).reranker_url,'')
  assert.equal(patches.at(-1).reranker_api_key,'')
  if(process.env.BCE_UI_SCREENSHOT){
    await page.getByRole('heading',{name:'System settings',exact:true}).scrollIntoViewIfNeeded()
    await page.screenshot({path:process.env.BCE_UI_SCREENSHOT,fullPage:true})
  }
  await page.getByRole('button',{name:'Switch language'}).click()
  await page.getByRole('heading',{name:'重排',exact:true}).waitFor()
  await page.setViewportSize({width:390,height:844})
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true)
  assert.deepEqual(errors,[])
  console.log('PASS: independent cards, probes, credentials, disable/restore, shared fallback, Chinese and mobile layout')
}finally{await browser.close()}
