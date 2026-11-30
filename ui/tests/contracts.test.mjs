import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import test from 'node:test'
import ts from 'typescript'

// Reuse the compiler already installed for npm build; no Node TS-loader requirement.
const load = async path => {
  const source=await readFile(new URL(path,import.meta.url),'utf8')
  const {outputText}=ts.transpileModule(source,{compilerOptions:{module:ts.ModuleKind.ESNext,target:ts.ScriptTarget.ES2022}})
  return import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`)
}

test('HTTP examples reuse the existing agent modes and preserve MCP workspace identity', async () => {
  const { agentPayload } = await load('../src/lib/projects.ts')
  const mcp={name:'same project',branch:'feature/a',worktree:true,snapshot_id:'ckpt-mcp'}
  assert.deepEqual(agentPayload(mcp,'auth'),{information_request:'auth',max_output_length:0,blobs:{checkpoint_id:'ckpt-mcp'},project_name:'same project',git:{branch:'feature/a',worktree:true}})
  assert.deepEqual(agentPayload({...mcp,source:'git',repository_id:'repo-one'},'auth'),{information_request:'auth',max_output_length:0,repository_id:'repo-one'})
  assert.deepEqual(agentPayload({...mcp,branch:undefined,worktree:false},'auth').git,{branch:'',worktree:false},'Branchless projects must not adopt a related branch through legacy metadata inference')
})

test('DELETE accepts 204 without parsing JSON and preserves CSRF', async () => {
  const { api, setCSRF } = await load('../src/api.ts')
  const original = globalThis.fetch
  let request
  globalThis.fetch = async (path, options) => { request = { path, options }; return new Response(null, { status: 204 }) }
  try {
    setCSRF('test-csrf')
    assert.equal(await api('/api/v1/repositories/repo-one', { method: 'DELETE' }), undefined)
    assert.equal(request.options.headers.get('X-CSRF-Token'), 'test-csrf')
    assert.equal(request.options.credentials, 'same-origin')
  } finally { globalThis.fetch = original }
})

test('same-name MCP and Git rows keep separate identities and operation routes', async () => {
  const { projectKey, projectPath } = await load('../src/lib/projects.ts')
  const mcp = { name: 'same/name', branch: 'feature/a', owner_id: 'owner' }
  const git = { ...mcp, source: 'git', repository_id: 'repo/a' }
  assert.notEqual(projectKey(mcp), projectKey(git))
  assert.equal(projectPath(mcp), '/api/v1/me/ace-projects/same%2Fname?branch=feature%2Fa')
  assert.equal(projectPath(mcp, 'graph'), '/api/v1/me/ace-projects/same%2Fname/graph?branch=feature%2Fa')
  assert.equal(projectPath(git), '/api/v1/repositories/repo%2Fa')
  assert.equal(projectPath(git, 'graph'), '/api/v1/repositories/repo%2Fa/graph')
  assert.equal(projectPath(git, 'sync-jobs'), '/api/v1/repositories/repo%2Fa/sync-jobs')
  assert.throws(() => projectPath({ ...git, repository_id: undefined }))
})

test('Git inspect depends on published snapshot even when sync failed or vectors are pending', async () => {
  const { canInspect } = await load('../src/lib/projects.ts')
  assert.equal(canInspect({ source: 'git', snapshot_id: '', sync: { status: 'failed' } }), false)
  assert.equal(canInspect({ source: 'git', snapshot_id: 'snap-old', chunk_count: 10, embedded_count: 0, sync: { status: 'failed' } }), true)
  assert.equal(canInspect({ snapshot_id: 'checkpoint', chunk_count: 10, embedded_count: 9 }), false)
  assert.equal(canInspect({ snapshot_id: 'checkpoint', chunk_count: 10, embedded_count: 10 }), true)
})

test('same-name Git sources remain distinguishable in search choices', async () => {
  const { projectChoiceQualifier } = await load('../src/lib/projects.ts')
  const git={name:'project',branch:'main',source:'git',repository_id:'one',remote_url:'https://github.com/team-a/repo.git'}
  const other={...git,repository_id:'two',remote_url:'https://gitlab.example.com/team-b/repo.git'}
  const mcp={name:'project',branch:'main',source:'mcp'}
  assert.equal(projectChoiceQualifier(git,[git],'Git 托管'),'')
  assert.equal(projectChoiceQualifier(git,[git,{...other,branch:'dev'}],'Git 托管'),'')
  assert.equal(projectChoiceQualifier(git,[git,mcp],'Git 托管'),'Git 托管')
  assert.equal(projectChoiceQualifier(mcp,[git,mcp],'MCP 工作区'),'MCP 工作区')
  assert.equal(projectChoiceQualifier(git,[git,other,mcp],'Git 托管'),'Git 托管 #1')
  assert.equal(projectChoiceQualifier(other,[git,other,mcp],'Git 托管'),'Git 托管 #2')
})

test('HTTP credentials are write-only: blank preserves, clear wins, and token-only replacement is allowed', async () => {
  const { sourcePayload } = await load('../src/lib/projects.ts')
  const draft = { name: 'Source', remote_url: 'https://github.com/a/b.git', credential_username: 'oauth2', credential_token: '' }
  assert.deepEqual(sourcePayload(draft, true, false), { name: 'Source', credential_username: 'oauth2' })
  assert.deepEqual(sourcePayload(draft, true, true), { name: 'Source', credential_username: 'oauth2', credential_token: null })
  assert.equal(sourcePayload({ ...draft, credential_token: 'fake-test-token' }, true, false).credential_token, 'fake-test-token')
  for(const editing of [false,true]) {
    const payload=sourcePayload({ ...draft, credential_username: '  ', credential_token: 'fake-test-token' }, editing, false)
    assert.equal(payload.credential_username, '') // The backend supplies oauth2 for HTTP Basic auth.
    assert.equal(payload.credential_token, 'fake-test-token')
  }
  assert.equal(sourcePayload({...draft,credential_token:'fake-test-token'},true,true).credential_token,null)
  assert.throws(() => sourcePayload({ ...draft, remote_url: 'https://user:pass@github.com/a/b' }, false, false))
})

test('connection tests validate drafts without a display name and preserve edit credential semantics', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  const draft={name:'',remote_url:'https://github.com/team/repo.git',credential_username:'git-user',credential_token:'fake-pat'}
  assert.deepEqual(sourceConnectionPayload(draft,false,false),{remote_url:draft.remote_url,credential_username:'git-user',credential_token:'fake-pat'})
  assert.deepEqual(sourceConnectionPayload({...draft,credential_token:''},true,false),{credential_username:'git-user'})
  assert.deepEqual(sourceConnectionPayload({...draft,credential_token:''},true,true),{credential_username:'git-user',credential_token:null})
  assert.deepEqual(sourceConnectionPayload({...draft,credential_username:''},false,false),{remote_url:draft.remote_url,credential_username:'',credential_token:'fake-pat'})
  assert.throws(()=>sourceConnectionPayload({...draft,remote_url:''},false,false))
})

test('HTTP and SSH clone addresses accept optional .git and preserve the supplied remote', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  for(const remote_url of [
    'http://git.example.com/team/repo', 'https://git.example.com/team/repo.git',
    'https://git.example.com/team/repo', 'http://127.0.0.1:8080/team/repo.git',
    'ssh://deploy@git.example.com:2222/team/repo', 'ssh://git.example.com/team/repo.git',
    'git@git.example.com:team/repo', 'git@git.example.com:team/repo.git',
    'git@[::1]:team/repo.git', 'ssh://git@[::1]:2222/team/repo',
  ]) {
    assert.deepEqual(sourceConnectionPayload({name:'',remote_url:`  ${remote_url}  `,credential_username:'',credential_token:''},false,false),{remote_url,credential_username:''})
  }
})

test('SSH transport detection selects private-key forms without misclassifying HTTP or local paths', async () => {
  const { isSSHRemote } = await load('../src/lib/projects.ts')
  assert.equal(typeof isSSHRemote,'function')
  for(const remote of ['ssh://git.example.com/team/repo','SSH://deploy@git.example.com/team/repo',' git@git.example.com:team/repo.git ','git@[::1]:team/repo'])assert.equal(isSSHRemote(remote),true)
  for(const remote of ['','http://git.example.com/team/repo','https://git.example.com/team/repo','C:/repo','/tmp/repo','file:///tmp/repo'])assert.equal(isSSHRemote(remote),false)
})

test('SSH keys reuse credential_token exactly and retain keep replace null-clear semantics', async () => {
  const { sourcePayload, sourceConnectionPayload } = await load('../src/lib/projects.ts')
  const key='-----BEGIN OPENSSH PRIVATE KEY-----\nfixture-only-not-a-real-key\n-----END OPENSSH PRIVATE KEY-----\n'
  for(const remote_url of ['ssh://deploy@git.example.com/team/repo','ssh://git.example.com/team/repo','git@git.example.com:team/repo']) {
    const draft={name:'SSH source',remote_url,credential_username:'',credential_token:key}
    assert.deepEqual(sourceConnectionPayload(draft,false,false),{remote_url,credential_username:'',credential_token:key})
    assert.deepEqual(sourcePayload({...draft,credential_token:''},true,false),{name:'SSH source',credential_username:''})
    assert.deepEqual(sourcePayload(draft,true,false),{name:'SSH source',credential_username:'',credential_token:key})
    assert.deepEqual(sourceConnectionPayload(draft,true,true),{credential_username:'',credential_token:null})
    assert.equal(sourceConnectionPayload({...draft,credential_username:'stale-http-user'},true,false).credential_username,'')
  }
})

test('clone validation rejects embedded passwords, HTTP usernames, malformed remotes and unsafe transports', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  for(const remote_url of [
    '', '/tmp/repo', './repo', 'C:/repo', 'file:///tmp/repo', 'ext::command', 'git://git.example.com/team/repo',
    'https://user@git.example.com/team/repo', 'https://user:fake-password@git.example.com/team/repo',
    'ssh://git:fake-password@git.example.com/team/repo', 'git:fake-password@git.example.com:team/repo',
    'https:///team/repo', 'ssh:///team/repo', 'https://git.example.com', 'ssh://git.example.com/',
    'git@git.example.com:', 'git@-host:team/repo', '-oProxyCommand=fixture',
    'https://git.example.com/team/repo?x=1', 'ssh://git.example.com/team/repo#branch',
    'git@git.example.com:team/repo?x=1', 'https://git.example.com/team/repo?',
    'git@git.example.com:team/repo\n--upload-pack=fixture', 'ssh://git.example.com/team/repo%0a',
    'https://git.example.com\\team/repo', 'https://git.example.com/team/repo%ZZ',
  ]) {
    assert.throws(()=>sourceConnectionPayload({name:'Source',remote_url,credential_username:'',credential_token:''},false,false),/Git (URL|address)/,remote_url)
  }
})

test('a repository URL in the username field produces an actionable validation error', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  for(const credential_username of ['https://git.example.com/team/repo','ssh://git@git.example.com/team/repo','git@git.example.com:team/repo']) {
    const draft={name:'Source',remote_url:'https://git.example.com/team/repo.git',credential_username,credential_token:'fake-pat'}
    for(const editing of [false,true])assert.throws(()=>sourceConnectionPayload(draft,editing,false),/Enter your Git username, not the repository URL/)
  }
})

test('clone paths preserve literal and escaped spaces, Unicode and valid punctuation across transports', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  for(const base of ['http://git.example.com/','https://git.example.com/','ssh://git@git.example.com/','git@git.example.com:']) {
    for(const path of [
      '团队/repo name.git', '%E5%9B%A2%E9%98%9F/repo%20name.git',
      'team/repo\u00a0name.git', 'team/repo;v=1&copy+$name.git',
      "team/repo'copy.git", 'team/repo!(copy)[v1].git', 'team/-repo.git', 'team/repo.git/',
    ]) {
      const remote_url=base+path
      assert.deepEqual(sourceConnectionPayload({name:'',remote_url,credential_username:'',credential_token:''},false,false),{remote_url,credential_username:''})
    }
  }
})

test('scp relative and absolute paths remain distinct and preserve their original payloads', async () => {
  const { sourceConnectionPayload, sourcePayload, isSSHRemote } = await load('../src/lib/projects.ts')
  for(const remote_url of [
    'git@git.example.com:team/repo', 'git@git.example.com:/team/repo',
    'git@git.example.com:srv/git/repo.git', 'git@git.example.com:/srv/git/repo.git',
    'git@[::1]:srv/git/repo.git', 'git@[::1]:/srv/git/repo.git',
    'git@git.example.com:/团队/repo name.git',
  ]) {
    const draft={name:'SCP source',remote_url,credential_username:'',credential_token:''}
    assert.equal(isSSHRemote(remote_url),true)
    assert.deepEqual(sourceConnectionPayload(draft,false,false),{remote_url,credential_username:''})
    assert.deepEqual(sourcePayload(draft,false,false),{name:'SCP source',remote_url,credential_username:''})
  }
})

test('clone paths reject traversal and ambiguous ASCII escapes before browser URL normalization', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  for(const base of ['https://git.example.com/','ssh://git@git.example.com/','git@git.example.com:']) {
    for(const path of [
      'team/../repo', 'team/./repo', 'team//repo', 'team/repo//', '//team/repo', 'C:/repo',
      ...(base==='git@git.example.com:'?[]:['/team/repo']),
      '/team/../repo', '/team/./repo', '/team//repo',
      'team/%2e%2e/repo', 'team%2frepo', 'team/repo%25', 'team/repo%2520name', 'team/%41repo',
      'team/repo%3Fbranch', 'team/repo%23branch', 'team/repo%5cname', 'team/repo%00',
      'team/repo%09', 'team/repo%7f', 'team/repo%FF', 'team/repo%ZZ',
      'team/repo"copy', 'team/repo`copy', 'team/repo|copy',
      'team/repo\tname', 'team/repo\rname', 'team/repo\nname', 'team/repo\u007fname',
      'team/'+('界'.repeat(1366)),
    ])assert.throws(()=>sourceConnectionPayload({name:'',remote_url:base+path,credential_username:'',credential_token:''},false,false),/Git URL/,path)
  }
})

test('relaxing clone paths retains authority, SSH username and injection validation', async () => {
  const { sourceConnectionPayload } = await load('../src/lib/projects.ts')
  for(const remote_url of [
    'https://git example.com/team/repo', 'https://git.example.com:/team/repo', 'https://git.example.com./team/repo',
    'https://%67it.example.com/team/repo', 'https://git.example.com:0/team/repo',
    'ssh://-oProxyCommand@git.example.com/team/repo', 'ssh://git;id@git.example.com/team/repo',
    'ssh://git:fake-password@git.example.com/team/repo', 'git@host;id:team/repo',
    'git@host`id`:team/repo', 'git@host$(id):team/repo', 'git@host|id:team/repo',
  ])assert.throws(()=>sourceConnectionPayload({name:'',remote_url,credential_username:'',credential_token:''},false,false),/Git URL/,remote_url)
})

test('Git transport errors render actionable English and Chinese messages through the locale provider', async () => {
  const require=createRequire(import.meta.url)
  const {createElement}=require('react'),{renderToStaticMarkup}=require('react-dom/server')
  const source=await readFile(new URL('../src/i18n.tsx',import.meta.url),'utf8')
  const {outputText}=ts.transpileModule(source,{fileName:'i18n.tsx',compilerOptions:{module:ts.ModuleKind.CommonJS,jsx:ts.JsxEmit.ReactJSX,target:ts.ScriptTarget.ES2022}})
  const module={exports:{}}
  new Function('require','module','exports',outputText)(require,module,module.exports)
  const {LocaleProvider,useI18n}=module.exports
  function Message({code,bare}) { const {t}=useI18n();return createElement('p',null,t('Connection test failed: {error}',{error:t(bare?code:'Git operation failed: '+code)})) }
  const original=Object.getOwnPropertyDescriptor(globalThis,'localStorage')
  try {
    for(const [code,en,zh] of [
      ['git_invalid_private_key',/invalid.*private key|private key.*invalid/i,/私钥.*无效|无效.*私钥/],
      ['git_key_passphrase_required',/without a passphrase|unencrypted private key/i,/无口令.*私钥/],
      ['git_ssh_unavailable',/SSH.*unavailable|SSH.*not.*available/i,/SSH.*不可用/],
      ['git_host_key_failed',/host key.*verif|verif.*host key/i,/主机密钥.*验证/],
      ['git_redirect_failed',/redirect.*failed|failed.*redirect/i,/重定向.*失败/],
    ]) {
      for(const [language,pattern] of [['en',en],['zh',zh]]) {
        Object.defineProperty(globalThis,'localStorage',{configurable:true,value:{getItem:()=>language}})
        const rendered=[false,true].map(bare=>renderToStaticMarkup(createElement(LocaleProvider,null,createElement(Message,{code,bare}))))
        for(const html of rendered) {
          assert.match(html,pattern)
          assert.doesNotMatch(html,/git_[a-z_]+|Git operation failed:|redirects are disabled|重定向.*禁用/)
        }
        assert.equal(rendered[0],rendered[1])
      }
    }
  } finally {
    if(original)Object.defineProperty(globalThis,'localStorage',original)
    else delete globalThis.localStorage
  }
})
