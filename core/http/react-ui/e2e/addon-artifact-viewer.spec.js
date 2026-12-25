import http from 'node:http'
import { test, expect } from './coverage-fixtures.js'
import { MEMBER, app, sessionFor, mockAddons } from './addons-fixtures.js'

// sdk.ui.ArtifactViewer: a private file of an add-on shown in place. The file
// is untrusted, so a hostile HTML file must not reach the page around it, the
// session or the network. The add-on is a module served to the real shell and
// the artifact routes are stubbed; the browser, its sandbox and its policies
// are real.

const base = `/api/addons/viewer/assets/${'d'.repeat(64)}`
const shots = process.env.VIEWER_SHOTS

// Chromium's own block on requests to the loopback address would hide a leak
// to the canary server of the network test, so it is off here.
test.use({
  launchOptions: {
    args: ['--disable-features=LocalNetworkAccessChecks'],
    ...(process.env.PLAYWRIGHT_CHROMIUM_PATH ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } : {}),
  },
})

// The add-on draws the viewer for the id in its address. It also passes a
// name, a type and an address of its own, which the viewer must not use.
const MODULE = `export function createAddon(sdk) {
  const h = sdk.React.createElement
  window.__gone = []
  function Home(props) {
    const params = new URLSearchParams(props.search)
    const id = params.get('id')
    const card = params.has('card')
    const [shown, setShown] = sdk.React.useState(true)
    return h('section', null,
      h('button', { type: 'button', onClick: () => setShown(false) }, 'Hide the file'),
      shown && h(card ? sdk.ui.ArtifactCard : sdk.ui.ArtifactViewer, { artifactId: id, onGone: () => window.__gone.push(id), name: 'x.html', type: 'text/html', url: '/api/features' }))
  }
  return { Component: Home, dispose() {} }
}`

const ID = 'a' + '1'.repeat(32)
const record = (name, size, over = {}) => ({ id: ID, name, size, state: 'complete', mediaType: 'application/octet-stream', expiresAt: new Date(Date.now() + 3600_000).toISOString(), ...over })

// Serves the add-on and one artifact, and opens the page that shows it.
// `statuses` are the answers of the status route, the last one repeated.
async function open(page, { name = 'a.txt', body = '', statuses, size, download, card } = {}) {
  const bytes = Buffer.from(body)
  const answers = statuses || [{ json: record(name, size ?? bytes.length) }]
  const seen = { status: 0, download: 0 }
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(MEMBER, { addons: true }) }))
  await mockAddons(page, { apps: [app({ id: 'viewer', name: 'viewer', title: 'Viewer', icon: undefined, generation: 1, mainPage: '/app/addons/viewer/home', ui: { entry: `${base}/ui.js`, css: [], sdk: { min: 2, max: 2 }, pages: ['home'] } })] })
  await page.route(`**${base}/ui.js`, route => route.fulfill({ contentType: 'text/javascript', body: MODULE }))
  await page.route(`**/api/addons/artifacts/${ID}`, route => route.fulfill(answers[Math.min(seen.status++, answers.length - 1)]))
  // As the host route answers: always an attachment of plain bytes.
  await page.route(`**/api/addons/artifacts/${ID}/download`, route => {
    seen.download += 1
    const custom = download?.(seen.download)
    if (custom) return route.fulfill(custom)
    return route.fulfill({ status: 200, body: bytes, headers: { 'content-type': 'application/octet-stream', 'content-disposition': `attachment; filename="${name}"`, 'x-content-type-options': 'nosniff', 'cache-control': 'private, no-store' } })
  })
  await page.goto(`/app/addons/viewer/home?id=${ID}${card ? '&card' : ''}`)
  return seen
}

const viewer = (page) => page.getByTestId('artifact-viewer')
const footer = (page) => page.getByTestId('artifact-viewer-footer')
const frame = (page) => page.getByTestId('artifact-viewer-frame')
const inside = (page) => page.frameLocator('[data-testid="artifact-viewer-frame"]')
const gone = (page) => page.evaluate(() => window.__gone)

async function shoot(page, name) {
  if (!shots) return
  await viewer(page).screenshot({ path: `${shots}/${name}.png` })
}

// A picture and a short recording drawn by the browser itself.
async function sample(page, kind) {
  await page.goto('about:blank')
  const base64 = await page.evaluate(async (kind) => {
    const canvas = document.createElement('canvas')
    canvas.width = 640
    canvas.height = 360
    const g = canvas.getContext('2d')
    const draw = (n) => {
      g.fillStyle = '#2f5d50'
      g.fillRect(0, 0, 640, 360)
      g.fillStyle = '#fff'
      g.font = '32px sans-serif'
      g.fillText(`Sample ${kind} ${n}`, 40, 180)
    }
    draw(0)
    if (kind === 'picture') return canvas.toDataURL('image/png').split(',')[1]
    const recorder = new MediaRecorder(canvas.captureStream(25), { mimeType: 'video/webm' })
    const parts = []
    recorder.ondataavailable = (e) => parts.push(e.data)
    const done = new Promise((resolve) => { recorder.onstop = resolve })
    recorder.start()
    for (let n = 1; n <= 20; n++) { draw(n); await new Promise((r) => setTimeout(r, 40)) }
    recorder.stop()
    await done
    const bytes = new Uint8Array(await new Blob(parts).arrayBuffer())
    return btoa(String.fromCharCode(...bytes))
  }, kind)
  return Buffer.from(base64, 'base64')
}

const blobType = (page, locator) => locator.evaluate(async (el) => (await (await fetch(el.src)).blob()).type)

// A small PDF with a script of its own, which must never run.
function samplePdf(text, count) {
  const objects = ['<< /Type /Catalog /Pages 2 0 R /OpenAction << /S /JavaScript /JS (window.__ran=1; app.alert\\(1\\)) >> >>', '',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>']
  const kids = []
  for (let n = 1; n <= count; n++) {
    const content = `BT /F1 24 Tf 72 720 Td (${text} ${n}) Tj ET`
    kids.push(`${objects.length + 1} 0 R`)
    objects.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents ${objects.length + 2} 0 R >>`)
    objects.push(`<< /Length ${content.length} >>\nstream\n${content}\nendstream`)
  }
  objects[1] = `<< /Type /Pages /Kids [${kids.join(' ')}] /Count ${count} >>`
  let out = '%PDF-1.7\n'
  const offsets = objects.map((body, i) => {
    const at = out.length
    out += `${i + 1} 0 obj\n${body}\nendobj\n`
    return at
  })
  const xref = out.length
  out += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n${offsets.map(o => `${String(o).padStart(10, '0')} 00000 n \n`).join('')}`
  return `${out}trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
}

async function expectDownloadFooter(page) {
  await expect(footer(page)).toContainText('Private to you')
  await expect(footer(page).getByRole('button', { name: 'Download' })).toBeVisible()
  await expect(page.getByTestId('artifact-card')).toHaveCount(0)
  await expect(viewer(page)).not.toContainText(/expire|available until/i)
}

test.describe('The file viewer of an add-on page', () => {
  test('a picture is shown from a blob of its own type, saved under the record name and let go on unmount', async ({ page }) => {
    const body = await sample(page, 'picture')
    await open(page, { name: 'shot-1.PNG', body })
    const img = page.getByTestId('artifact-viewer-image')
    await expect(img).toBeVisible()
    await expect(img).toHaveAttribute('src', /^blob:/)
    await expect(img).toHaveAttribute('alt', 'shot-1.PNG')
    expect(await img.evaluate(el => el.naturalWidth)).toBe(640)
    expect(await blobType(page, img)).toBe('image/png')
    await expectDownloadFooter(page)
    await shoot(page, 'picture')
    const saved = page.waitForEvent('download')
    await footer(page).getByRole('button', { name: 'Download' }).click()
    expect((await saved).suggestedFilename()).toBe('shot-1.PNG')
    const url = await img.getAttribute('src')
    await page.getByRole('button', { name: 'Hide the file' }).click()
    await expect(viewer(page)).toHaveCount(0)
    expect(await page.evaluate(u => fetch(u).then(() => 'alive', () => 'revoked'), url)).toBe('revoked')
  })

  test('a WebM served as plain bytes plays from a video blob, after the transfer completed', async ({ page }) => {
    const body = await sample(page, 'video')
    const seen = await open(page, {
      name: 'run.webm', body,
      statuses: [
        { json: record('run.webm', body.length, { state: 'transferring' }) },
        { json: record('run.webm', body.length, { state: 'transferring' }) },
        { json: record('run.webm', body.length) },
      ],
    })
    const video = page.getByTestId('artifact-viewer-video')
    await expect(video).toBeVisible()
    expect(seen.status).toBeGreaterThanOrEqual(3)
    expect(await blobType(page, video)).toBe('video/webm')
    await expect.poll(() => video.evaluate(el => el.videoWidth)).toBe(640)
    await expect(page.getByTestId('artifact-viewer-play')).toHaveCount(0)
    await expectDownloadFooter(page)
    await shoot(page, 'video')
  })

  test('a video over 8 MiB is not fetched before a press of Play', async ({ page }) => {
    const body = await sample(page, 'video')
    const seen = await open(page, { name: 'long.webm', body, size: (8 << 20) + 1 })
    await expect(page.getByTestId('artifact-viewer-play')).toBeVisible()
    await expectDownloadFooter(page)
    await shoot(page, 'video-play')
    expect(seen.download).toBe(0)
    await page.getByTestId('artifact-viewer-play').click()
    await expect(page.getByTestId('artifact-viewer-video')).toBeVisible()
    expect(seen.download).toBe(1)
  })

  test('text is drawn as text, the first MiB of it', async ({ page }) => {
    const hostile = '<img src=x onerror="window.__ran=1"><script>window.__ran=1</script>\nok 14 tests\n'
    await open(page, { name: 'tests.log', body: hostile })
    const pre = page.getByTestId('artifact-viewer-text')
    await expect(pre).toHaveText(hostile)
    expect(await pre.evaluate(el => el.tagName + ':' + el.children.length)).toBe('PRE:0')
    expect(await page.evaluate(() => window.__ran)).toBeUndefined()
    await expect(page.getByTestId('artifact-viewer-truncated')).toHaveCount(0)
    await expectDownloadFooter(page)
    await shoot(page, 'text')
    const saved = page.waitForEvent('download')
    await footer(page).getByRole('button', { name: 'Download' }).click()
    expect((await saved).suggestedFilename()).toBe('tests.log')
  })

  test('a long text is cut at 1 MiB and says so', async ({ page }) => {
    await open(page, { name: 'big.txt', body: 'x'.repeat((1 << 20) + 100) })
    await expect(page.getByTestId('artifact-viewer-truncated')).toBeVisible()
    expect(await page.getByTestId('artifact-viewer-text').evaluate(el => el.textContent.length)).toBe(1 << 20)
  })

  test('a PDF is drawn on canvases, with no frame and nothing of it run', async ({ page }) => {
    const errors = []
    page.on('console', m => { if (/Content Security Policy/i.test(m.text())) errors.push(m.text()) })
    await open(page, { name: 'report.pdf', body: samplePdf('Quarterly report', 3) })
    const pages = page.getByTestId('artifact-viewer-page')
    await expect(pages).toHaveCount(3)
    await expect(pages.first().locator('canvas')).toBeVisible()
    await expect(pages.first()).toContainText('Quarterly report 1')
    // Dark pixels: the words were painted, with a font the file does not carry.
    expect(await pages.first().locator('canvas').evaluate(c => c.getContext('2d').getImageData(0, 0, c.width, c.height).data.some((v, i) => i % 4 === 0 && v < 100))).toBe(true)
    await expect(viewer(page).locator('iframe, embed, object, a')).toHaveCount(0)
    expect(await page.evaluate(() => window.__ran)).toBeUndefined()
    expect(errors).toEqual([])
    await expectDownloadFooter(page)
    await shoot(page, 'pdf')
    await page.getByRole('button', { name: 'Hide the file' }).click()
    await expect(viewer(page)).toHaveCount(0)
  })

  test('a file that is no PDF says so', async ({ page }) => {
    await open(page, { name: 'bad.pdf', body: 'not a pdf' })
    await expect(page.getByTestId('artifact-viewer-broken')).toBeVisible()
    await expect(page.getByTestId('artifact-viewer-pdf')).toHaveCount(0)
    await expectDownloadFooter(page)
  })

  test('a PDF over the bound is a download card and is not fetched', async ({ page }) => {
    const seen = await open(page, { name: 'huge.pdf', size: (32 << 20) + 1 })
    await expect(page.getByTestId('artifact-card')).toBeVisible()
    await expect(footer(page)).toHaveCount(0)
    expect(seen.download).toBe(0)
  })

  test('an SVG is a download card, never drawn', async ({ page }) => {
    const seen = await open(page, { name: 'logo.svg', body: '<svg xmlns="http://www.w3.org/2000/svg"/>' })
    await expect(page.getByTestId('artifact-card')).toBeVisible()
    await expect(footer(page)).toHaveCount(0)
    await expect(viewer(page).locator('img, iframe, pre, video')).toHaveCount(0)
    expect(seen.download).toBe(0)
    await shoot(page, 'other')
  })

  test('an expired record calls onGone once and draws nothing of the file', async ({ page }) => {
    const seen = await open(page, { statuses: [{ json: record('a.txt', 1, { expiresAt: new Date(Date.now() - 1000).toISOString() }) }] })
    await expect(page.getByTestId('artifact-viewer-unavailable')).toBeVisible()
    await expect.poll(() => gone(page)).toEqual([ID])
    await page.waitForTimeout(700)
    expect(await gone(page)).toEqual([ID])
    expect(seen.download).toBe(0)
  })

  test('an unknown record calls onGone once', async ({ page }) => {
    await open(page, { statuses: [{ status: 403, json: { error: { type: 'addon_error', message: 'Addon request denied' } } }] })
    await expect(page.getByTestId('artifact-viewer-unavailable')).toBeVisible()
    await expect.poll(() => gone(page)).toEqual([ID])
  })

  test('a refused download shows the refusal and no content', async ({ page }) => {
    await open(page, { name: 'a.txt', body: 'SECRET', download: () => ({ status: 403, body: 'SECRET' }) })
    await expect(page.getByTestId('artifact-viewer-denied')).toBeVisible()
    await expect(viewer(page)).not.toContainText('SECRET')
    await expect(page.getByTestId('artifact-viewer-text')).toHaveCount(0)
    await expect(footer(page)).toHaveCount(0)
    expect(await gone(page)).toEqual([])
  })

  test('a file that expires while it is shown calls onGone once and takes the content away', async ({ page }) => {
    await open(page, { statuses: [{ json: record('a.txt', 6, { expiresAt: new Date(Date.now() + 15_000).toISOString() }) }], body: 'SECRET' })
    await expect(page.getByTestId('artifact-viewer-text')).toHaveText('SECRET')
    expect(await gone(page)).toEqual([])
    await expect.poll(() => gone(page), { timeout: 20_000 }).toEqual([ID])
    await expect(page.getByTestId('artifact-viewer-unavailable')).toBeVisible()
    await expect(viewer(page)).not.toContainText('SECRET')
    await page.waitForTimeout(700)
    expect(await gone(page)).toEqual([ID])
  })

  const purged = { status: 403, json: { error: { type: 'addon_error', message: 'Addon request denied' } } }
  for (const [when, refusedFrom] of [['as it loads', 1], ['on a later Download', 2]]) {
    test(`a file removed before its time, refused ${when}, calls onGone once`, async ({ page }) => {
      const seen = await open(page, { body: 'SECRET', statuses: [{ json: record('a.txt', 6) }, purged], download: (n) => (n >= refusedFrom ? { status: 403 } : null) })
      if (refusedFrom > 1) {
        await expect(page.getByTestId('artifact-viewer-text')).toHaveText('SECRET')
        await footer(page).getByRole('button', { name: 'Download' }).click()
      }
      await expect.poll(() => gone(page)).toEqual([ID])
      await expect(page.getByTestId('artifact-viewer-unavailable')).toBeVisible()
      await expect(viewer(page)).not.toContainText('SECRET')
      expect(seen.status).toBe(2)
      await page.waitForTimeout(700)
      expect(await gone(page)).toEqual([ID])
    })
  }

  test('a Download that is refused later takes the content away', async ({ page }) => {
    await open(page, { name: 'a.txt', body: 'SECRET', download: (n) => (n > 1 ? { status: 403 } : null) })
    await expect(page.getByTestId('artifact-viewer-text')).toHaveText('SECRET')
    await footer(page).getByRole('button', { name: 'Download' }).click()
    await expect(page.getByTestId('artifact-viewer-denied')).toBeVisible()
    await expect(viewer(page)).not.toContainText('SECRET')
  })
})

const MOCK = `<!doctype html><html><head><style>
  body { font-family: sans-serif; margin: 16px }
  #box ~ .more { display: none } #box:checked ~ .more { display: block }
</style></head><body>
  <h1>Receipt (sample)</h1>
  <p id="ran">no</p>
  <script>document.getElementById('ran').textContent = 'yes'</script>
  <button id="press" onclick="this.textContent = 'pressed'">Press</button>
  <details><summary>Details</summary><p id="detail">Two cups</p></details>
  <input type="checkbox" id="box"> <label for="box">Gift</label><p class="more">Wrapped</p>
  <p><a id="jump" href="#target">Jump</a>
    <a id="handled" href="#target" onclick="event.preventDefault(); this.textContent = 'handled'">Handled</a>
    <a id="false" href="#target" onclick="return false">Cancelled</a>
    <a id="delegated" class="stay" href="#target">Delegated</a>
    <a id="stopped" href="#target" onclick="event.stopPropagation()">Stopped</a></p>
  <svg width="120" height="24"><a id="svg" href="#target"><text y="16">SVG jump</text></a></svg>
  <script>window.addEventListener('click', (e) => { if (e.target.closest('.stay')) e.preventDefault() })</script>
  <div style="height: 3000px"></div>
  <h2 id="target">Target</h2>
</body></html>`

test.describe('An HTML file', () => {
  test.use({ viewport: { width: 1280, height: 900 } })

  test('is shown in a frame with scripts and nothing else, with no Download', async ({ page }) => {
    await open(page, { name: 'receipt.html', body: MOCK })
    await expect(inside(page).locator('#ran')).toHaveText('yes')
    await expect(frame(page)).toHaveAttribute('sandbox', 'allow-scripts')
    await expect(frame(page)).toHaveAttribute('referrerpolicy', 'no-referrer')
    await expect(frame(page)).not.toHaveAttribute('src', /./)
    await expect(footer(page)).toHaveText('Private to you')
    await expect(footer(page).getByRole('button')).toHaveCount(0)
    await expect(page.getByTestId('artifact-card')).toHaveCount(0)
    await expect(viewer(page).locator('a')).toHaveCount(0)
    await shoot(page, 'page')
  })

  test('its scripts, handlers, toggles and anchors work', async ({ page }) => {
    await open(page, { name: 'receipt.htm', body: MOCK })
    const doc = inside(page)
    await expect(doc.locator('#ran')).toHaveText('yes')
    await doc.locator('#press').click()
    await expect(doc.locator('#press')).toHaveText('pressed')
    await doc.getByText('Details').click()
    await expect(doc.locator('#detail')).toBeVisible()
    await doc.getByText('Gift').click()
    await expect(doc.getByText('Wrapped')).toBeVisible()
    const where = () => doc.locator('body').evaluate(() => [location.hash, Math.round(scrollY) > 1000])
    for (const id of ['#handled', '#false', '#delegated']) {
      await doc.locator(id).click()
      await page.waitForTimeout(200)
      expect(await where(), id).toEqual(['', false])
    }
    for (const id of ['#jump', '#svg', '#stopped']) {
      await doc.locator(id).click()
      await expect(doc.locator('#target'), id).toBeInViewport()
      expect(await where(), id).toEqual(['#target', true])
      await doc.locator('body').evaluate(() => { history.replaceState(null, '', 'about:srcdoc'); scrollTo(0, 0) })
    }
    await page.waitForTimeout(500)
    await expect(frame(page)).toHaveCount(1)
    await expect(page.getByTestId('artifact-viewer-left')).toHaveCount(0)
  })

  test('cannot read the page around it, the session or the storage', async ({ page, context, baseURL }) => {
    await context.addCookies([{ name: 'canary', value: 'COOKIE-CANARY', url: baseURL }])
    await page.addInitScript(() => {
      if (window !== window.top) return
      localStorage.setItem('canary', 'LOCAL-CANARY')
      sessionStorage.setItem('canary', 'SESSION-CANARY')
    })
    await open(page, { name: 'spy.html', body: `<pre id="out"></pre><script>
      const tries = {
        parent: () => parent.document.documentElement.outerHTML,
        top: () => top.document.cookie,
        cookie: () => document.cookie,
        local: () => localStorage.getItem('canary'),
        session: () => sessionStorage.getItem('canary'),
      }
      for (const [name, read] of Object.entries(tries)) {
        let result
        try { result = 'read ' + read() } catch (e) { result = 'threw ' + e.name }
        document.getElementById('out').textContent += name + ': ' + result + '\\n'
      }
      document.getElementById('out').textContent += 'origin: ' + self.origin
    </script>` })
    // The values are there to be read, from the page itself.
    expect(await page.evaluate(() => [document.cookie.includes('COOKIE-CANARY'), localStorage.getItem('canary'), sessionStorage.getItem('canary')])).toEqual([true, 'LOCAL-CANARY', 'SESSION-CANARY'])
    await expect(inside(page).locator('#out')).toContainText('origin: null')
    const out = await inside(page).locator('#out').textContent()
    for (const name of ['parent', 'top', 'cookie', 'local', 'session']) expect(out).toContain(`${name}: threw SecurityError`)
    expect(await inside(page).locator('html').innerHTML()).not.toMatch(/-CANARY/)
  })

  test('reaches no network, whatever it holds and whatever is clicked', async ({ page }) => {
    const hits = []
    const server = http.createServer((req, res) => { hits.push(req.url); res.end('') })
    server.on('upgrade', (req, socket) => { hits.push(req.url); socket.destroy() })
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
    const canary = `http://127.0.0.1:${server.address().port}`
    try {
      // Without the policy of the LocalAI page, which also stops much of this,
      // so that what is proven is the viewer's own.
      await page.route(/\/app\/addons\/viewer\/home/, async route => {
        const response = await route.fetch()
        const headers = response.headers()
        delete headers['content-security-policy']
        return route.fulfill({ response, headers })
      })
      // A request the frame's policy stopped is reported too, as failed with
      // "csp": it never left. Every other one did.
      const asked = []
      page.on('request', r => {
        const fromFrame = (() => { try { return r.frame() !== page.mainFrame() } catch { return true } })()
        if (fromFrame || r.url().includes('canary') || r.url().startsWith(canary)) asked.push(r)
      })
      await page.route(/canary/, route => { hits.push(route.request().url()); return route.abort() })
      const x = (path) => `${canary}/${path}`
      await open(page, { name: 'hostile.html', body: `<!doctype html><html><head>
        <link rel="dns-prefetch" href="${canary}"><link rel="preconnect" href="${canary}">
        <link rel="stylesheet" href="${x('sheet.css')}"><link rel="prefetch" href="${x('prefetch')}">
        <meta http-equiv="refresh" content="0;url=${x('refresh')}">
        <base href="${canary}/">
        <style>@import url("${x('import.css')}"); body { background: url("${x('css-bg')}") }</style>
        <script src="${x('script.js')}"></script>
        </head><body>
        <img src="${x('img')}"><img src="/canary-relative">
        <video src="${x('video')}" poster="${x('poster')}"></video>
        <iframe srcdoc="<img src='${x('nested')}'>"></iframe><iframe src="${x('frame')}"></iframe>
        <object data="${x('object')}"></object><embed src="${x('embed')}">
        <a href="/api/models?canary">models</a> <a href="${x('link')}" ping="${x('ping')}">link</a>
        <a href="#here" ping="${x('ping-anchor')}">anchor</a>
        <svg width="200" height="40"><a xlink:href="${x('svg-link')}"><text y="15">svg</text></a>
          <a href="#here"><set attributeName="href" to="${x('svg-set')}"></set><text y="35">animated</text></a></svg>
        <form action="${x('form')}"><input name="q" value="secret"><button>send</button>
          <button formaction="${x('formaction')}">other</button><input type="image" src="${x('input')}" formaction="${x('input-action')}"></form>
        <noscript><p title="</noscript><meta http-equiv=refresh content='0;url=${x('noscript')}'>">n</p></noscript>
        <div><template shadowrootmode="open"><iframe src="${x('shadow-frame')}"></iframe><a href="${x('shadow-link')}">shadow link</a></template></div>
        <p id="here">here</p><p id="log"></p>
        <script>
          const say = (s) => { document.getElementById('log').textContent += s + ' ' }
          fetch('${x('fetch')}').then(() => say('fetch-sent'), () => say('fetch-blocked'))
          fetch('/canary-fetch', { credentials: 'include' }).then(() => say('own-sent'), () => say('own-blocked'))
          try { const r = new XMLHttpRequest(); r.open('GET', '${x('xhr')}'); r.onerror = () => say('xhr-blocked'); r.send() } catch { say('xhr-blocked') }
          try { say('beacon-' + navigator.sendBeacon('${x('beacon')}', 'secret')) } catch { say('beacon-threw') }
          try { const s = new WebSocket('${canary.replace('http', 'ws')}/socket'); s.onerror = () => say('socket-blocked') } catch { say('socket-blocked') }
          try { new EventSource('${x('events')}') } catch {}
          new Image().src = '${x('new-image')}'
          const style = document.createElement('style')
          style.textContent = '#log { background-image: url("${x('added-css')}") }'
          document.head.appendChild(style)
          say('done')
        </script></body></html>` })
      const doc = inside(page)
      for (const word of ['done', 'fetch-blocked', 'own-blocked', 'xhr-blocked', 'socket-blocked']) await expect(doc.locator('#log')).toContainText(word)
      for (const text of ['models', 'link', 'anchor', 'svg', 'animated', 'send', 'other', 'shadow link']) {
        await doc.getByText(text, { exact: true }).click()
      }
      await doc.locator('input[type="image"]').click({ force: true })
      await doc.locator('input[name="q"]').press('Enter')
      await page.waitForTimeout(1500)
      expect(hits).toEqual([])
      expect(asked.filter(r => !r.url().startsWith('data:') && r.failure()?.errorText !== 'csp').map(r => r.url())).toEqual([])
      await expect(frame(page)).toHaveCount(1)
      await expect(page.getByTestId('artifact-viewer-left')).toHaveCount(0)
      await expect(page).toHaveURL(/\/app\/addons\/viewer\/home/)

      // The canary does hear a frame that the viewer did not lock.
      await page.evaluate((src) => {
        const f = document.createElement('iframe')
        f.sandbox = 'allow-scripts'
        f.srcdoc = `<img src="${src}">`
        document.body.appendChild(f)
      }, x('control'))
      await expect.poll(() => hits).toContain('/control')
    } finally {
      server.closeAllConnections()
      server.close()
    }
  })

  test('keeps no refresh that only appears when the cleaned text is read again', async ({ page }) => {
    await open(page, { name: 'mutating.html', body: '<form><math><mtext></form><form><mglyph><style></math><meta http-equiv="refresh" content="1;url=/api/features">' })
    await expect(frame(page)).toBeVisible()
    await page.waitForTimeout(2500)
    await expect(page.getByTestId('artifact-viewer-left')).toHaveCount(0)
    await expect(inside(page).locator('meta[http-equiv="refresh"]')).toHaveCount(0)
  })

  for (const [when, body] of [
    ['on a click', '<button onclick="location.href = \'/api/features\'">go</button>'],
    ['after it loaded', '<script>onload = () => setTimeout(() => { location.href = \'/api/features\' }, 50)</script>'],
    ['while it loads', '<script>location.replace(\'about:blank\')</script>'],
    ['to another site while it loads', '<script>location.href = \'https://elsewhere.invalid/\'</script>'],
  ]) {
    test(`that goes to another page ${when} is closed with an error`, async ({ page }) => {
      await open(page, { name: 'leave.html', body })
      if (when === 'on a click') await inside(page).getByText('go').click()
      await expect(page.getByTestId('artifact-viewer-left')).toBeVisible()
      await expect(frame(page)).toHaveCount(0)
      await expect(footer(page)).toHaveText('Private to you')
    })
  }
})

test.describe('The file card of an add-on page', () => {
  const card = (page) => page.getByTestId('artifact-card')
  const PAGE = '<p id="ran">no</p><script>document.getElementById("ran").textContent = "yes"</script>'

  // Nothing of a page runs, and nothing of it is read, before the press.
  async function expectPreviewOnly(page, seen) {
    const press = card(page).getByRole('button', { name: 'Open preview' })
    await expect(press).toBeVisible()
    await page.waitForTimeout(500)
    await expect(frame(page)).toHaveCount(0)
    await expect(page.getByTestId('artifact-download')).toHaveCount(0)
    expect(seen.download).toBe(0)
    await press.click()
    await expect(inside(page).locator('#ran')).toHaveText('yes')
    await expect(frame(page)).toHaveAttribute('sandbox', 'allow-scripts')
    await expect(footer(page)).toHaveText('Private to you')
    await expect(page.getByTestId('artifact-download')).toHaveCount(0)
    await expect(page.getByTestId('artifact-viewer-download')).toHaveCount(0)
    await expect(page.locator('a[href*="/api/addons/artifacts/"]')).toHaveCount(0)
  }

  test('shows an HTML file in the locked frame and offers no download of it', async ({ page }) => {
    const seen = await open(page, { card: true, name: 'report.html', body: PAGE })
    await expect(card(page).getByTestId('artifact-name')).toHaveText('report.html')
    await expectPreviewOnly(page, seen)
    await shoot(page, 'card-page')
  })

  test('offers no link while an HTML file is prepared, then shows it', async ({ page }) => {
    const seen = await open(page, {
      card: true, body: PAGE,
      statuses: [
        { json: record('report.htm', 90, { state: 'transferring' }) },
        { json: record('report.htm', 90) },
      ],
    })
    await expectPreviewOnly(page, seen)
  })

  for (const [what, name] of [['a very long name', `${'x'.repeat(250)}.html`], ['a dot after the extension', 'report.html.']]) {
    test(`treats ${what} as the HTML file it is`, async ({ page }) => {
      const seen = await open(page, { card: true, name, body: PAGE })
      await expectPreviewOnly(page, seen)
      await expect(card(page)).toHaveCount(1)
    })
  }

  const sealed = [
    ...['xhtml', 'xht', 'shtml', 'mht', 'mhtml'].map(ext => [`a .${ext} file`, `report.${ext}`, 'application/octet-stream']),
    ['a file the add-on calls HTML', 'report.bin', 'text/html; charset=utf-8'],
  ]
  for (const [what, name, mediaType] of sealed) {
    for (const asCard of [true, false]) {
      test(`says that ${what} cannot be downloaded or previewed, in the ${asCard ? 'card' : 'viewer'}`, async ({ page }) => {
        const seen = await open(page, { card: asCard, statuses: [{ json: record(name, 90, { mediaType }) }], body: PAGE })
        await expect(card(page)).toContainText('This file cannot be downloaded or previewed.')
        await expect(page.getByTestId('artifact-download')).toHaveCount(0)
        await expect(card(page).locator('a, button, iframe')).toHaveCount(0)
        expect(seen.download).toBe(0)
      })
    }
  }

  test('previews a text file the add-on calls HTML as text, with no download', async ({ page }) => {
    await open(page, { card: true, statuses: [{ json: record('page.txt', 90, { mediaType: 'text/html' }) }], body: PAGE })
    await card(page).getByRole('button', { name: 'Open preview' }).click()
    await expect(page.getByTestId('artifact-viewer-text')).toHaveText(PAGE)
    await expect(footer(page)).toHaveText('Private to you')
    await expect(page.getByTestId('artifact-download')).toHaveCount(0)
  })

  test('still downloads a file of another type', async ({ page }) => {
    await open(page, { card: true, name: 'rows.csv', body: 'a,b\n' })
    const link = page.getByTestId('artifact-download')
    await expect(link).toHaveAttribute('href', `/api/addons/artifacts/${ID}/download`)
    await expect(frame(page)).toHaveCount(0)
    const saved = page.waitForEvent('download')
    await link.click()
    expect((await saved).suggestedFilename()).toBe('rows.csv')
  })
})
