// README screenshots of a live BCE console, with every personal value
// swapped for demo data before the page ever renders it.
//
//   BCE_BASE_URL=https://your-host node shoot.mjs login admin  # admin session (admin pages)
//   BCE_BASE_URL=https://your-host node shoot.mjs login user   # account with projects (user pages)
//   BCE_BASE_URL=https://your-host node shoot.mjs              # all shots
//   BCE_BASE_URL=https://your-host node shoot.mjs overview search
//
// Masking happens on the wire: /api/v1 JSON responses are rewritten
// (usernames, emails, avatars, project names, branches, IPs, keys, tokens)
// so the UI renders consistent fake data; API key fields and the token are
// additionally blurred. Search runs only against a public project
// (BCE_SHOT_PUBLIC) so result snippets never show private code.
import { chromium } from 'playwright'
import { spawn } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const BASE = (process.env.BCE_BASE_URL || '').replace(/\/+$/, '')
// One saved session per role: user pages need an account that owns
// projects, admin pages need an admin. Without a user session the user
// pages fall back to the admin one.
const stateFile = role => path.join(os.tmpdir(), `bce-shots-${role}.json`)
const OUT = path.resolve(process.env.BCE_SHOT_OUT || path.join(here, '../../.github/assets'))
const PUBLIC = new Set((process.env.BCE_SHOT_PUBLIC || 'better-context-engine,bce-tool-rs,dsh-bce').split(',').map(s => s.trim()).filter(Boolean))
const QUERY = process.env.BCE_SHOT_QUERY || '混合检索的 RRF 融合和重排是在哪里实现的？'
const LANG = process.env.BCE_SHOT_LANG || 'zh'
const VIEWPORT = { width: 1470, height: 714 }

if (!BASE) { console.error('BCE_BASE_URL is required'); process.exit(1) }

// name → output file, hash route, whether it needs the signed-in session.
const SHOTS = [
  { name: 'landing', file: 'bce-landing.png', hash: '', auth: false },
  { name: 'mcp', file: 'bce-mcp.png', hash: 'mcp', auth: false },
  { name: 'skill', file: 'bce-skill.png', hash: 'skill', auth: false },
  { name: 'login', file: 'bce-login.png', hash: 'login', auth: false },
  { name: 'overview', file: 'bce-overview.png', hash: 'overview', auth: 'user' },
  { name: 'projects', file: 'bce-projects.png', hash: 'repositories', auth: 'user' },
  { name: 'search', file: 'bce-search.png', hash: 'search', auth: 'user', action: runSearch },
  { name: 'mcp-usage', file: 'bce-mcp-usage.png', hash: 'mcp-usage', auth: 'user' },
  { name: 'account', file: 'bce-account.png', hash: 'account', auth: 'user' },
  { name: 'admin-users', file: 'bce-admin-users.png', hash: 'users', auth: 'admin' },
  { name: 'admin-analytics', file: 'bce-admin-analytics.png', hash: 'analytics', auth: 'admin' },
  { name: 'admin-projects', file: 'bce-admin-projects.png', hash: 'all-repositories', auth: 'admin' },
  { name: 'admin-mcp', file: 'bce-admin-mcp.png', hash: 'mcp-admin', auth: 'admin' },
  { name: 'admin-settings', file: 'bce-admin-settings.png', hash: 'infrastructure', auth: 'admin', action: openModelServices },
  { name: 'admin-quota', file: 'bce-admin-quota.png', hash: 'quota', auth: 'admin' },
  { name: 'admin-announcements', file: 'bce-admin-announcements.png', hash: 'announcements', auth: 'admin' },
  { name: 'admin-audit', file: 'bce-admin-audit.png', hash: 'audit', auth: 'admin' },
]

// ---------- pseudonyms ----------

const USER_POOL = ['alice', 'bob', 'carol', 'dave', 'erin', 'frank', 'grace', 'heidi', 'ivan', 'judy', 'kevin', 'laura', 'mike', 'nina', 'oscar', 'peggy', 'quinn', 'rachel', 'steve', 'tina', 'ursula', 'victor', 'wendy', 'xavier', 'yvonne', 'zack', 'amber', 'bruce', 'chloe', 'derek', 'elena', 'felix', 'gina', 'henry', 'iris', 'jason', 'kate', 'leo', 'maria', 'noah', 'olivia', 'paul', 'rosa', 'sam', 'tom', 'uma', 'vera', 'will']
const PROJECT_POOL = ['acme-web', 'payments-api', 'mobile-app', 'data-pipeline', 'auth-service', 'docs-site', 'infra-terraform', 'search-gateway', 'billing-worker', 'admin-portal', 'notification-hub', 'ml-training', 'design-system', 'edge-proxy', 'order-service', 'user-service', 'inventory-api', 'chat-bot', 'report-engine', 'cli-tools']
const KEEP_BRANCHES = new Set(['main', 'master', 'dev', 'develop', 'trunk'])
const BRANCH_POOL = ['feature/search-ui', 'feature/billing', 'fix/login-flow', 'refactor/cache', 'release/1.2', 'feature/onboarding', 'chore/deps', 'feature/dark-mode']

class Namer {
  constructor(pool, prefix, keep = () => false) { this.pool = pool; this.prefix = prefix; this.keep = keep; this.map = new Map() }
  set(real, fake) { this.map.set(real, fake) }
  get(real) {
    if (!real || this.keep(real)) return real
    if (!this.map.has(real)) { const i = this.map.size; this.map.set(real, this.pool[i] || `${this.prefix}${i + 1}`) }
    return this.map.get(real)
  }
}
const users = new Namer(USER_POOL, 'user')
const projects = new Namer(PROJECT_POOL, 'project-', n => PUBLIC.has(n))
const branches = new Namer(BRANCH_POOL, 'feature/branch-', b => KEEP_BRANCHES.has(b))
const ips = new Map()
const fakeIP = ip => {
  if (!ips.has(ip)) { const n = ips.size + 10; ips.set(ip, ip.includes(':') ? `2001:db8::${n.toString(16)}` : `203.0.113.${n}`) }
  return ips.get(ip)
}
const FAKE_TOKEN = 'bce_' + '7f3a9c2e'.repeat(5)
const fakeMasked = v => v.split('\n').map((l, i) => l.trim() ? `sk-demo${'•'.repeat(12)}${String(i + 1).padStart(4, '0')}` : l).join('\n')

const esc = s => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
const EMAIL = /[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g
const IPV4 = /\b(?:\d{1,3}\.){3}\d{1,3}\b/g
const userByID = new Map() // user id → username, for audit targets
// Audit labels are "name" or "name (branch)"; purged projects are no longer
// listed anywhere, so they get their pseudonyms here.
const projectLabel = x => {
  const m = /^(.*) \((.*)\)$/.exec(x)
  return m ? `${projects.get(m[1])} (${branches.get(m[2])})` : projects.get(x)
}
let known = null // regex of every real name seen during prefetch
const swapKnown = m => users.map.get(m) ?? projects.map.get(m) ?? branches.map.get(m) ?? m
function buildKnown() {
  const all = [...users.map.keys(), ...projects.map.keys(), ...branches.map.keys()].filter(s => s.length >= 3)
  all.sort((a, b) => b.length - a.length)
  known = all.length ? new RegExp(`(?<![A-Za-z0-9_-])(${all.map(esc).join('|')})(?![A-Za-z0-9_-])`, 'g') : null
}
const scrub = s => {
  s = s.replace(EMAIL, 'user@example.com').replace(IPV4, m => fakeIP(m))
  return known ? s.replace(known, swapKnown) : s
}

const USER_KEYS = new Set(['username', 'owner_username', 'linuxdo_username', 'actor', 'author'])
function rewrite(v) {
  if (Array.isArray(v)) return v.map(rewrite)
  if (v && typeof v === 'object') {
    const out = {}
    for (const [k, x] of Object.entries(v)) out[k] = field(k, x, v)
    return out
  }
  return typeof v === 'string' ? scrub(v) : v
}
function field(k, x, obj) {
  if (typeof x !== 'string' || !x) return k === 'metadata' && x && typeof x === 'object' ? metadata(x) : rewrite(x)
  // A LinuxDo name can equal another account's username: show the row's own pseudonym.
  if (k === 'linuxdo_username' && typeof obj.username === 'string' && obj.username) return users.get(obj.username)
  if (USER_KEYS.has(k)) return users.get(x)
  if (k === 'email') return `${typeof obj.username === 'string' && obj.username ? users.get(obj.username) : 'user'}@example.com`
  if (k === 'avatar_url') return ''
  if (k === 'name' && ('snapshot_id' in obj || 'file_count' in obj)) return projects.get(x)
  if (k === 'branch') return branches.get(x)
  if (k === 'token') return FAKE_TOKEN
  if (k === 'masked' || k.endsWith('api_key')) return fakeMasked(x)
  if (k === 'target_id' && obj.target_type === 'user') return users.get(userByID.get(x) ?? x)
  if (k === 'target_id' && obj.target_type === 'ace_project') return projectLabel(x)
  return scrub(x)
}
// Audit metadata: any key mentioning "ip" is an address, v4 or v6.
function metadata(m) {
  const out = {}
  for (const [k, x] of Object.entries(m)) out[k] = typeof x === 'string' && /(^|_)ip(_|$)|addr/i.test(k) && x ? fakeIP(x) : rewrite(x)
  return out
}

// Public projects first so the console's default selection (search page)
// lands on a project whose code may appear in a screenshot.
const publicFirst = list => [...list].sort((a, b) => Number(PUBLIC.has(b.name)) - Number(PUBLIC.has(a.name)))

// ---------- session ----------

// Sign-in runs in a plain Chrome started without automation flags (a
// Playwright-launched browser fails the Cloudflare Turnstile check); the
// script attaches over CDP only to read the session once signed in. The
// throwaway profile keeps the user's everyday Chrome untouched.
const CHROME = process.env.BCE_SHOT_CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
async function login(role) {
  if (!['user', 'admin'].includes(role)) throw new Error('usage: node shoot.mjs login user|admin')
  const STATE = stateFile(role)
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'bce-shots-profile-'))
  const port = 9300 + Math.floor(Math.random() * 500)
  const chrome = spawn(CHROME, [`--remote-debugging-port=${port}`, `--user-data-dir=${profile}`, '--no-first-run', '--no-default-browser-check', `${BASE}/#login`], { stdio: 'ignore' })
  const cleanup = () => { try { chrome.kill() } catch {} fs.rmSync(profile, { recursive: true, force: true }) }
  try {
    let browser = null
    for (let i = 0; i < 30 && !browser; i++) {
      await new Promise(r => setTimeout(r, 1000))
      browser = await chromium.connectOverCDP(`http://127.0.0.1:${port}`).catch(() => null)
    }
    if (!browser) throw new Error('could not attach to Chrome')
    const ctx = browser.contexts()[0]
    console.log(`Sign in as the ${role} account in the opened Chrome window (waiting up to 10 minutes)…`)
    const deadline = Date.now() + 10 * 60_000
    while (Date.now() < deadline) {
      const res = await ctx.request.get(`${BASE}/api/v1/me`).catch(() => null)
      if (res && res.ok()) {
        await ctx.storageState({ path: STATE })
        fs.chmodSync(STATE, 0o600)
        console.log(`Signed in; session saved to ${STATE}`)
        return
      }
      await new Promise(r => setTimeout(r, 2000))
    }
    throw new Error('timed out waiting for sign-in')
  } finally {
    cleanup()
  }
}

let allowedSnapshots = new Set()
async function prefetch(ctx, role) {
  const get = async p => { const r = await ctx.request.get(BASE + p); return r.ok() ? r.json() : null }
  const me = await get('/api/v1/me')
  if (!me) throw new Error(`${role} session expired: run "node shoot.mjs login ${role}" again`)
  const self = me.user.role === 'admin' && role === 'admin' ? 'admin' : 'demo'
  // The account's own username is authoritative; its LinuxDo name may equal
  // another account's username, so it only fills a gap.
  users.set(me.user.username, self)
  if (me.user.linuxdo_username && !users.map.has(me.user.linuxdo_username)) users.set(me.user.linuxdo_username, self)
  const admin = me.user.role === 'admin'
  const adminUsers = admin ? await get('/api/v1/admin/users') : null
  const mine = await get('/api/v1/me/ace-projects')
  const all = admin ? await get('/api/v1/admin/ace-projects') : null
  const audit = admin ? await get('/api/v1/admin/audit-log') : null
  const usage = admin ? await get('/api/v1/admin/ace-usage?days=90') : null
  for (const u of adminUsers?.users || []) userByID.set(u.id, u.username)
  const sorted = arr => [...new Set(arr.filter(Boolean))].sort()
  sorted([...(adminUsers?.users || []).flatMap(u => [u.username, u.linuxdo_username]), ...(all?.projects || []).map(p => p.owner_username), ...(audit?.events || []).map(e => e.actor), ...(usage?.usage || []).map(u => u.username)]).forEach(u => users.get(u))
  const projs = [...(mine?.projects || []), ...(all?.projects || [])]
  sorted(projs.map(p => p.name)).forEach(n => projects.get(n))
  sorted(projs.map(p => p.branch)).forEach(b => branches.get(b))
  for (const p of mine?.projects || []) if (PUBLIC.has(p.name) && p.snapshot_id) allowedSnapshots.add(p.snapshot_id)
  buildKnown()
  console.log(`[${role}] ${me.user.role} session; masking ${users.map.size} users, ${projects.map.size} projects, ${branches.map.size} branches; ${allowedSnapshots.size} public snapshot(s) searchable`)
}

async function maskRoutes(ctx) {
  const api = u => u.origin === new URL(BASE).origin && u.pathname.startsWith('/api/v1/') && u.pathname !== '/api/v1/events'
  await ctx.route(api, async route => {
    const req = route.request(), url = new URL(req.url())
    if (url.pathname === '/api/v1/me/announcement') return route.fulfill({ json: { announcement: null } })
    if (url.pathname === '/api/v1/search/inspect') {
      const sid = JSON.parse(req.postData() || '{}').snapshot_id
      if (!allowedSnapshots.has(sid)) return route.fulfill({ status: 403, json: { error: 'screenshot: non-public project', code: 'forbidden' } })
    }
    const res = await route.fetch()
    if (!(res.headers()['content-type'] || '').includes('application/json')) return route.fulfill({ response: res })
    let body = await res.json()
    if (/\/ace-projects$/.test(url.pathname) && Array.isArray(body.projects)) body = { ...body, projects: publicFirst(body.projects) }
    return route.fulfill({ response: res, json: rewrite(body) })
  })
}

// ---------- shots ----------

// Turnstile never renders for a headless browser and would leave a blank gap.
const BLUR_CSS = '.api-keys-input,.key-row code,.token-row code{filter:blur(4px)}.turnstile-box{display:none}'

async function settle(page) {
  await page.waitForLoadState('load')
  await page.waitForTimeout(2500)
}

async function runSearch(page) {
  if (!allowedSnapshots.size) { console.warn('search: no public project indexed, shooting the empty page'); return }
  await page.locator('.search-workbench textarea').fill(QUERY)
  await page.waitForTimeout(500)
  const done = page.waitForResponse(r => r.url().endsWith('/api/v1/search/inspect'), { timeout: 30_000 })
  await page.locator('.query-actions button').click()
  await done
  await page.waitForTimeout(1500)
}

// System settings opens on its General tab; the models are on the second.
async function openModelServices(page) {
  await page.locator('.page-infrastructure [role=tab]').nth(1).click()
  await page.waitForTimeout(500)
}

async function main() {
  if (process.argv[2] === 'login') return login(process.argv[3] || 'admin')
  const wanted = process.argv.slice(2)
  const shots = wanted.length ? SHOTS.filter(s => wanted.includes(s.name)) : SHOTS
  if (!shots.length) throw new Error(`unknown shot; choose from: ${SHOTS.map(s => s.name).join(' ')}`)
  const has = role => fs.existsSync(stateFile(role))
  if (shots.some(s => s.auth === 'admin') && !has('admin')) throw new Error('no admin session: run "node shoot.mjs login admin" first')
  if (shots.some(s => s.auth === 'user') && !has('user') && !has('admin')) throw new Error('no session: run "node shoot.mjs login user" first')
  if (shots.some(s => s.auth === 'user') && !has('user')) console.warn('no user session: user pages use the admin account')
  fs.mkdirSync(OUT, { recursive: true })

  const browser = await chromium.launch({ channel: 'chrome' })
  const opts = { viewport: VIEWPORT, deviceScaleFactor: 2, locale: LANG === 'zh' ? 'zh-CN' : 'en-US', timezoneId: 'Asia/Shanghai', colorScheme: 'light', reducedMotion: 'reduce' }
  const prefs = `localStorage.setItem('bce-theme','light');localStorage.setItem('bce-language',${JSON.stringify(LANG)})`
  const anon = await browser.newContext(opts)
  await anon.addInitScript(prefs)
  const ctxs = { false: anon }
  for (const role of ['admin', 'user']) {
    if (!shots.some(s => s.auth === role)) continue
    const file = has(role) ? stateFile(role) : stateFile('admin')
    const ctx = await browser.newContext({ ...opts, storageState: file })
    await ctx.addInitScript(prefs)
    await prefetch(ctx, has(role) ? role : 'admin')
    await maskRoutes(ctx)
    ctxs[role] = ctx
  }
  // One long-lived console page per account: the live-events stream takes
  // ~20 s to open through the proxy chain, so it is awaited once and pages
  // are then switched by hash, like a user clicking the sidebar.
  const consoles = {}
  const consoleFor = async (role, hash) => {
    if (consoles[role]) {
      await consoles[role].evaluate(h => { location.hash = h }, hash)
      return consoles[role]
    }
    const page = consoles[role] = await ctxs[role].newPage()
    await page.goto(`${BASE}/#${hash}`)
    await page.addStyleTag({ content: BLUR_CSS })
    await page.waitForSelector('.live-state:not(.offline)', { timeout: 60_000 }).catch(() => console.warn(`[${role}] live events not connected; pill shows "connecting"`))
    return page
  }
  try {
    for (const s of shots) {
      let page
      if (s.auth) page = await consoleFor(s.auth, s.hash)
      else {
        page = await anon.newPage()
        await page.goto(`${BASE}/${s.hash ? '#' + s.hash : ''}`)
        await page.addStyleTag({ content: BLUR_CSS })
      }
      await settle(page)
      if (s.action) await s.action(page)
      await page.screenshot({ path: path.join(OUT, s.file) })
      console.log(`✓ ${s.file}`)
      if (!s.auth) await page.close()
    }
  } finally {
    await browser.close()
  }
}

main().catch(e => { console.error(e.message || e); process.exit(1) })
