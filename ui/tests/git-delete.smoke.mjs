// Focused deletion workflow against deterministic API responses; no real data is deleted.
import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { createRequire } from 'node:module'
const require=createRequire(import.meta.url)
const {chromium}=require(process.env.BCE_PLAYWRIGHT_MODULE||'playwright')
const browser=await chromium.launch({headless:true})
try {
  const context=await browser.newContext()
  await context.addInitScript(()=>localStorage.setItem('bce-language','zh'))
  const page=await context.newPage()
  page.setDefaultTimeout(5000)
  const source={id:'source-1',name:'12',remote_url:'https://git.example.com/team/repo.git',credential_username:'',credential_configured:false}
  const project={name:'same-name',branch:'main',source:'git',git_source_id:source.id,repository_id:'repo-one',snapshot_id:'snap-one',file_count:1,chunk_count:1,embedded_count:1,storage_bytes:20,updated_at:'2026-11-27T10:00:00Z'}
  let dependencies=[project],detailFailed=false,detailDelay=0,raceConflict=false
  const requests=[],errors=[]
  page.on('pageerror',e=>errors.push(e.message))
  await page.route('**/api/v1/**',async route=>{
    const path=new URL(route.request().url()).pathname,method=route.request().method()
    requests.push({path,method})
    const send=(data,status=200)=>route.fulfill({status,contentType:'application/json',body:JSON.stringify(data)})
    if(path==='/api/v1/me')return send({user:{id:'u1',username:'test',role:'user'},csrf_token:'fixture'})
    if(path==='/api/v1/me/announcement')return send({announcement:null})
    if(path==='/api/v1/events')return route.fulfill({contentType:'text/event-stream',body:': connected\n\n'})
    if(path==='/api/v1/git-sources')return send({sources:[source],enabled:true,available:true})
    if(path==='/api/v1/me/ace-projects')return send({projects:[project,{...project,repository_id:'other-repo',git_source_id:'other-source'},{...project,source:'mcp',git_source_id:undefined,repository_id:undefined}]})
    if(path==='/api/v1/git-sources/source-1'&&method==='GET') {
      if(detailDelay)await new Promise(resolve=>setTimeout(resolve,detailDelay))
      return detailFailed?send({error:'fixture detail unavailable'},503):send({source,repositories:dependencies})
    }
    if(path==='/api/v1/git-sources/source-1'&&method==='DELETE') {
      if(raceConflict) { dependencies=[project];return send({code:'git_source_in_use',error:'delete the managed repositories first'},409) }
      return route.fulfill({status:204})
    }
    return send({error:'Unexpected fixture route'},404)
  })
  const click=(name,root=page)=>root.getByRole('button',{name,exact:true}).click()
  const deletes=()=>requests.filter(r=>r.method==='DELETE').length
  await page.goto('http://127.0.0.1:5173/#git')
  await click('删除')
  let dialog=page.getByRole('dialog',{name:'删除 Git 配置',exact:true})
  await dialog.getByText('该配置仍被 1 个托管项目使用，暂时无法删除。',{exact:true}).waitFor()
  await dialog.getByText('same-name',{exact:true}).waitFor()
  await dialog.getByText('main',{exact:true}).waitFor()
  assert.equal(await dialog.getByRole('button',{name:'删除',exact:true}).count(),0)
  assert.equal(deletes(),0)
  const output=new URL('../node_modules/.cache/bce-ui/',import.meta.url)
  await mkdir(output,{recursive:true})
  const screenshot=async name=>page.screenshot({path:new URL(name,output).pathname.replace(/^\/([A-Za-z]:)/,'$1'),fullPage:true,animations:'disabled'})
  await screenshot('git-delete-desktop.png')
  await page.setViewportSize({width:390,height:844})
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false)
  await screenshot('git-delete-mobile.png')
  await click('查看相关项目',dialog)
  await page.getByRole('button',{name:'清除配置筛选',exact:true}).waitFor()
  assert.equal(new URLSearchParams(page.url().split('?')[1]).get('git_source'),source.id)
  await page.getByRole('row').filter({hasText:'same-name'}).waitFor()
  assert.equal(await page.getByRole('row').filter({hasText:'same-name'}).count(),1)
  await click('清除配置筛选')
  await page.waitForFunction(()=>document.querySelectorAll('tbody tr').length===3)
  assert.equal(deletes(),0)

  await page.goto('http://127.0.0.1:5173/#git')
  detailFailed=true
  await click('删除')
  await dialog.getByRole('button',{name:'Retry',exact:true}).or(dialog.getByRole('button',{name:'重试',exact:true})).waitFor()
  assert.equal(await dialog.getByRole('button',{name:'删除',exact:true}).isDisabled(),true)
  detailFailed=false
  await dialog.getByRole('button',{name:'Retry',exact:true}).or(dialog.getByRole('button',{name:'重试',exact:true})).click()
  await dialog.getByRole('button',{name:'查看相关项目',exact:true}).waitFor()
  await click('取消',dialog)

  dependencies=[];detailDelay=250
  await click('删除')
  assert.equal(await dialog.getByRole('button',{name:'删除',exact:true}).isDisabled(),true)
  await dialog.getByText('只删除 BCE 中的 Git 配置和保存的凭据，不会删除远端仓库。',{exact:true}).waitFor()
  raceConflict=true
  await click('删除',dialog)
  await dialog.getByRole('button',{name:'查看相关项目',exact:true}).waitFor()
  assert.equal(await dialog.getByRole('button',{name:'删除',exact:true}).count(),0)
  assert.match(await dialog.innerText(),/暂时无法删除|请先删除相关项目/)
  assert.doesNotMatch(await dialog.innerText(),/delete the managed repositories first|git_source_in_use/)
  await click('取消',dialog)

  await click('切换语言')
  await click('Delete')
  dialog=page.getByRole('dialog',{name:'Delete Git configuration',exact:true})
  await dialog.getByText('This configuration is used by 1 managed project(s) and cannot be deleted yet.',{exact:true}).waitFor()
  await dialog.getByRole('button',{name:'View related projects',exact:true}).waitFor()
  await click('Cancel',dialog)
  dependencies=[];raceConflict=false;detailDelay=0
  await click('Delete')
  await dialog.getByText('Only the Git configuration and saved credentials in BCE will be deleted. The remote repository will not be deleted.',{exact:true}).waitFor()
  await click('Delete',dialog)
  await page.getByText('Git configuration deleted.',{exact:true}).waitFor()
  assert.equal(deletes(),2)
  assert.deepEqual(errors,[])
  console.log('PASS: Chinese/English deletion, dependency preview, source-ID project navigation, loading/retry, concurrent 409, empty-source deletion and mobile layout.')
} finally {await browser.close()}
