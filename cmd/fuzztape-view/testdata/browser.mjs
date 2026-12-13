import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { pathToFileURL } from 'node:url'
import { join } from 'node:path'
import { once } from 'node:events'
import { setTimeout as sleep } from 'node:timers/promises'
import assert from 'node:assert/strict'
const requests = []
const dir = mkdtempSync(join(tmpdir(), 'studio-browser-'))
const browser = spawn(
  process.env.BROWSER_PATH || '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
  [
    '--headless=new',
    '--no-first-run',
    '--disable-background-networking',
    '--disable-extensions',
    '--no-default-browser-check',
    '--remote-debugging-port=0',
    '--user-data-dir=' + join(dir, 'profile'),
    'about:blank',
  ],
  { stdio: 'ignore' },
)
const errors = []
async function wait(probe, what) {
  const until = Date.now() + 30000
  let last
  do {
    try {
      const result = await probe()
      if (result) return result
    } catch (e) {
      last = e
    }
    await sleep(50)
  } while (Date.now() < until && browser.exitCode == null)
  throw new Error(what + ' timed out: ' + last)
}
async function close(child) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return
  const exit = once(child, 'exit')
  child.kill('SIGTERM')
  const timer = setTimeout(() => child.kill('SIGKILL'), 6000)
  await exit
  clearTimeout(timer)
}
let ws
try {
  const port = await wait(
    () => readFileSync(join(dir, 'profile', 'DevToolsActivePort'), 'utf8').split('\n')[0],
    'Brave startup',
  )
  const tab = await wait(
    async () =>
      (await (await fetch('http://127.0.0.1:' + port + '/json/list')).json()).find(
        (t) => t.type === 'page',
      ),
    'page',
  )
  ws = new WebSocket(tab.webSocketDebuggerUrl)
  await once(ws, 'open')
  let seq = 0
  const pending = new Map()
  ws.onmessage = ({ data }) => {
    const m = JSON.parse(data)
    if (m.method === 'Network.requestWillBeSent' && /^https?:/.test(m.params.request.url))
      requests.push(m.params.request.url)
    if (m.method === 'Runtime.exceptionThrown')
      errors.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text)
    if (m.method === 'Runtime.consoleAPICalled' && ['error', 'assert'].includes(m.params.type))
      errors.push(m.params.args.map((a) => a.value || a.description))
    if (m.method === 'Log.entryAdded' && m.params.entry.level === 'error') errors.push(m.params.entry)
    pending.get(m.id)?.(m)
  }
  function call(method, params = {}) {
    return new Promise((resolve, reject) => {
      const id = ++seq,
        timeout = setTimeout(() => reject(Error('Timeout on ' + method)), 45000)
      pending.set(id, (m) => {
        clearTimeout(timeout)
        pending.delete(id)
        if (m.error) reject(Error(JSON.stringify(m.error)))
        else resolve(m.result)
      })
      ws.send(JSON.stringify({ method, params, id }))
    })
  }
  async function js(expression) {
    const { result, exceptionDetails } = await call('Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise: true,
    })
    if (exceptionDetails) throw Error(JSON.stringify(exceptionDetails))
    return result.value
  }
  const view = (width, height) =>
    call('Emulation.setDeviceMetricsOverride', {
      width,
      height,
      deviceScaleFactor: 1,
      mobile: width < 600,
    })
  for (const k of ['Page', 'Runtime', 'Network', 'Log']) await call(k + '.enable')
  const out = process.argv[2]
  assert.ok(out, 'provide the absolute path of a directory containing index.html')
  const snap = async (name) => {
    await sleep(330)
    writeFileSync(
      join(out, name + '.png'),
      Buffer.from((await call('Page.captureScreenshot', { format: 'png' })).data, 'base64'),
    )
  }
  await view(1280, 1060)
  await call('Network.emulateNetworkConditions', {
    offline: true,
    latency: 0,
    downloadThroughput: 0,
    uploadThroughput: 0,
  })
  await call('Page.navigate', { url: pathToFileURL(join(out, 'index.html')).href })
  await wait(
    () => js("!!document.querySelector('#viewer>div')?.shadowRoot?.querySelector('.roll')"),
    'first tape',
  )
  await js(`
    window.r=()=>document.querySelector('#viewer>div').shadowRoot
    window.q=s=>r().querySelector(s)
    window.items=s=>[...r().querySelectorAll(s)]
    window.studies=JSON.parse(document.querySelector('#data').textContent)
  `)
  await snap('desktop')
  for (const width of [1280, 390]) {
    await view(width, width === 390 ? 844 : 1060)
    for (let k = 0; k < 3; k++) {
      await js('document.querySelectorAll("nav button")[' + k + '].click()')
      for (const j of [0, 1]) {
        await js('items(".switcher button")[' + j + '].click()')
        if (width === 390 && k === 0 && j === 0) await snap('phone')
        const report = await js(`(()=>{
          const data=studies[${k}][${j}?'reduced':'original']
          const bytes=items('.byte')
          if(bytes.length!==data.hex.length/2) throw Error('byte count')
          for(const [i,b] of bytes.entries()){
            b.click()
            const op=data.splits.findLastIndex(s=>s<=i)
            if(!items('.row')[op].matches('[aria-pressed=true]')) throw Error('wrong row')
            const bits=[...b.querySelectorAll('i')].map(x=>x.className?'1':'0').join('')
            if(parseInt(bits,2)!==parseInt(data.hex.slice(i*2,i*2+2),16)) throw Error('wrong bits')
          }
          for(const [i,b] of items('.row').entries()){
            b.click()
            const selected=items('.byte[aria-pressed=true]')
            if(selected.length!==data.splits[i+1]-data.splits[i]) throw Error('wrong range')
            if(!q('.info').textContent.includes(data.ops[i].state)) throw Error('wrong post-state')
          }
          if(q('.warning p').textContent!==data.message) throw Error('wrong message')
          if(!q('.step:last-child').disabled) throw Error('advanced past end')
          return [document.documentElement.scrollWidth, data.ops.length,bytes.length]
        })()`)
        assert.equal(report[0], width)
        console.log('PASS', width, k, j, report[1], 'ops', report[2], 'bytes')
        if (width === 1280 && k === 0 && j === 1) await snap('shrunk')
      }
    }
  }
  await view(1240, 920)
  await js("q('.play').click()")
  await wait(() => js("q('.play').getAttribute('aria-pressed')==='false'"), 'autoplay')
  assert.equal(await js("q('.progress').textContent"), '2 / 2')
  await js("q('.compare').click(); q('.tools button:last-child').click()")
  assert.equal(await js("q('.progress').textContent"), '6 / 6')
  assert.ok(await js("q('.roll').scrollWidth>q('.tape').clientWidth"))
  await js("q('.tools button:nth-child(2)').click(); q('.play').click(); q('.step:last-child').click()")
  assert.equal(await js("q('.play').getAttribute('aria-pressed')"), 'false')
  await js("q('.step:last-child').focus()")
  await call('Input.dispatchKeyEvent', { type: 'keyDown', key: 'ArrowRight', code: 'ArrowRight' })
  assert.equal(await js("q('.progress').textContent"), '3 / 6')
  const file = async (data) =>
    js(`(()=>{const dt=new DataTransfer()
    dt.items.add(new File([${JSON.stringify(data)}],'report.jsonl'))
    dispatchEvent(new DragEvent('drop',{dataTransfer:dt}))})()`)
  const data = process.argv[3]
    ? readFileSync(process.argv[3], 'utf8')
    : [
        {
          kind: 'failure',
          phase: 'check',
          op: 0,
          message: 'broken',
          source: 'seed',
          token: 'example',
          replay: 'go test',
          ops: [{ name: 'read', state: 'balance=-1', outcome: 'applied' }],
        },
        { kind: 'pass', source: 'replay', token: 'example' },
        { kind: 'rejected', source: 'replay', token: 'bad', reason: 'invalid' },
        { kind: 'health', failed: true, summary: 'no progress' },
        { kind: 'health', failed: false, summary: 'ok' },
      ]
        .map((r) => JSON.stringify({ v: 1, test: 'TestReportChild', ...r }))
        .join('\n')
  await file(data)
  await wait(() => js('document.querySelectorAll("option").length===5'), 'import')
  for (const [i, text] of [
    'balance=-1',
    'Replay passed',
    'no verdict',
    'Health check failed',
    'Health check',
  ].entries()) {
    await js(
      'document.querySelector("select").selectedIndex=' +
        i +
        ';document.querySelector("select").onchange()',
    )
    assert.ok(await js('r().textContent.includes(' + JSON.stringify(text) + ')'))
    assert.equal(await js("items('.byte').length"), 0)
  }
  await file('{"v":9}')
  await wait(() => js('!document.querySelector("#error").hidden'), 'bad import')
  assert.ok(await js('r().textContent.includes("Health check")'))
  await js("document.querySelector('#close').click()")
  await view(390, 844)
  await sleep(200)
  await js("q('.jump').click()")
  await snap('failure')
  assert.ok(await js("q('.byte[aria-pressed=true]').getBoundingClientRect().right<=390"))
  const command = process.argv[4]
  if (command) {
    // Start from a fresh document, as when opening a CLI export from disk.
    const page = async (name, input, ...args) => {
      const path = join(dir, name + '.html')
      execFileSync(command, ['-o', path, ...args, '-'], { input })
      const url = pathToFileURL(path).href
      await call('Page.navigate', { url })
      await wait(
        () => js('location.href === ' + JSON.stringify(url + '#report') +
          ' && !!document.querySelector("#viewer>div")?.shadowRoot'),
        name,
      )
      await js('window.root = () => document.querySelector("#viewer>div").shadowRoot')
      assert.equal(await js('document.documentElement.scrollWidth > innerWidth'), false)
    }
    await page('report', data)
    assert.equal(await js('document.querySelectorAll("option").length'), 5)
    await js(`
      const picker = document.querySelector('select')
      picker.selectedIndex = 2
      picker.onchange()
      document.querySelector('nav button').click()
      document.querySelector('nav button:last-child').click()
    `)
    assert.ok(await js('root().textContent.includes("no verdict")'))
    const [demo] = JSON.parse(await js('document.querySelector("#data").textContent'))
    const shrunk = join(dir, 'shrunk.jsonl')
    writeFileSync(shrunk, JSON.stringify(demo.reduced))
    await page('pair', JSON.stringify(demo.original), '-shrunk', shrunk)
    for (const [i, run] of [demo.original, demo.reduced].entries()) {
      await js('root().querySelectorAll(".switcher button")[' + i + '].click()')
      assert.equal(await js('root().querySelectorAll(".row").length'), run.ops.length)
      assert.equal(await js('root().querySelectorAll(".byte").length'), run.hex.length / 2)
    }
    console.log('PASS preloaded report, return from gallery and paired CLI exports')
  }
  assert.deepEqual(requests, [])
  assert.deepEqual(errors, [])
  console.log('PASS playback, zoom, keyboard, report kinds, invalid input, zero HTTP requests')
} finally {
  ws?.close()
  await close(browser)
  rmSync(dir, { recursive: true, force: true })
}
