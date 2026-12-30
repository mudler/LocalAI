import { test, expect } from './coverage-fixtures.js'

// The AI access of a page with the pages API stubbed: the consent card that a
// page with grants shows before it runs, and the "What can this page use?"
// sheet, which publishes and revokes author grants from the owner's own
// session (X-LocalAI-Confirm with the page name).

const GRANTS = [
  { kind: 'model', id: 'qwen3', mode: 'viewer' },
  { kind: 'agent', id: 'helper', mode: 'author', limits: { rate_per_minute: 5, daily_tokens: 2000 } },
  { kind: 'chat', mode: 'viewer' },
]

const TOOL = {
  name: 'tool', path: '/pages/tool', title: 'Research tool', icon: 'search', description: 'Asks an agent',
  source: 'own', author: 'you', updated_by: 'you', rev: 3, size: 100, hash: 'h1', grants: GRANTS,
  get updated_at() { return new Date().toISOString() },
}

const HTML = '<!doctype html><body><p id="ready">ready</p></body>'

async function stub(page, state) {
  state.calls = []
  await page.route(/\/api\/chats\/agents(\?.*)?$/, (route) => route.fulfill({ json: { agents: [{ id: 'helper', name: 'Research helper' }] } }))
  await page.route(/\/api\/chats\/pages(\?.*)?$/, (route) => route.fulfill({ json: { pages: [TOOL] } }))
  await page.route(/\/api\/chats\/pages\/tool(\?.*)?$/, (route) => route.fulfill({ json: { page: TOOL, html: HTML } }))
  await page.route(/\/api\/chats\/pages\/tool\/grants(\/.*)?$/, (route) => {
    const req = route.request()
    state.calls.push({ method: req.method(), url: new URL(req.url()).pathname, confirm: req.headers()['x-localai-confirm'] || '', body: req.method() === 'PUT' ? req.postDataJSON() : null })
    if (req.method() === 'PUT') {
      const body = req.postDataJSON()
      if (state.changed) return route.fulfill({ status: 409, json: { error: 'the page changed' } })
      state.published = [{ kind: body.kind, id: body.id, limits: body.limits, confirmed_at: new Date().toISOString(), stale: false }]
      return route.fulfill({ json: state.published[0] })
    }
    if (req.method() === 'DELETE') {
      state.published = []
      return route.fulfill({ status: 204, body: '' })
    }
    return route.fulfill({ json: { hash: 'h1', declared: GRANTS, published: state.published } })
  })
}

test('a page with grants asks first, says who each call runs as, and opens after Allow', async ({ page }) => {
  const state = { published: [] }
  await stub(page, state)
  await page.goto('/app/pages/tool')
  const card = page.getByTestId('page-ai-consent')
  await expect(card).toBeVisible()
  await expect(card.getByTestId('page-ai-grants').locator('li')).toHaveCount(3)
  await expect(card.getByTestId('page-ai-badge-author')).toHaveCount(1)
  await expect(card.getByTestId('page-ai-limits')).toBeVisible()
  await expect(card.getByTestId('page-ai-shared-agent')).toBeVisible()
  // The chat asks before each message and has the viewer's tools; the
  // author's agent runs with its own tools and skills and the author's access.
  await expect(card.getByTestId('page-ai-chat-note')).toContainText('tools and skills of your chats')
  await expect(card.getByTestId('page-ai-agent-tools')).toContainText('its own tools and skills')
  await expect(card.getByTestId('page-ai-agent-tools')).toContainText("access")
  await expect(card.getByTestId('page-ai-tools')).toContainText('the page cannot answer for it')
  await card.getByTestId('page-ai-allow').click()
  await expect(page.getByTestId('page-ai-consent')).toHaveCount(0)
})

test('the AI access sheet lists the grants and publishes and revokes from the owner session', async ({ page }) => {
  const state = { published: [] }
  await stub(page, state)
  await page.goto('/app/pages/tool')
  await page.getByTestId('page-ai-without').click()
  await page.getByTestId('page-ai-open').click()
  const sheet = page.getByTestId('page-ai-settings')
  // The chat grant is the switch, not a row of the access list.
  await expect(sheet.getByTestId('page-ai-row')).toHaveCount(2)
  await expect(sheet.getByTestId('page-ai-switch')).toBeChecked()
  await expect(sheet.getByTestId('page-ai-author-warning')).toBeVisible()
  await expect(sheet.getByTestId('page-ai-unpublished')).toHaveCount(1)
  // The agent row names the agent and says it runs with its tools and skills.
  await expect(sheet.getByTestId('page-ai-row').filter({ hasText: 'Research helper' })).toHaveCount(1)
  await expect(sheet.getByTestId('page-ai-row-tools')).toHaveCount(1)
  await expect(sheet.getByTestId('page-ai-tools-warning')).toContainText('with your access in author mode')

  await sheet.getByTestId('page-ai-publish').click()
  await expect(sheet.getByTestId('page-ai-revoke')).toBeVisible()
  const put = state.calls.find((c) => c.method === 'PUT')
  expect(put).toMatchObject({ url: '/api/chats/pages/tool/grants/published', confirm: 'tool' })
  expect(put.body.hash).toBe('h1')

  await sheet.getByTestId('page-ai-revoke').click()
  await expect(sheet.getByTestId('page-ai-unpublished')).toHaveCount(1)
  const del = state.calls.find((c) => c.method === 'DELETE')
  expect(del).toMatchObject({ url: '/api/chats/pages/tool/grants/published/agent/helper', confirm: 'tool' })
  expect(state.calls.every((c) => c.confirm === 'tool')).toBe(true)

  // The chat has its own switch: the form offers only models and agents.
  await sheet.getByTestId('page-ai-add').click()
  await expect(sheet.getByTestId('page-ai-kind').locator('option')).toHaveCount(2)
})

test('a publish for a page that changed shows why nothing was published', async ({ page }) => {
  const state = { published: [], changed: true }
  await stub(page, state)
  await page.goto('/app/pages/tool')
  await page.getByTestId('page-ai-without').click()
  await page.getByTestId('page-ai-open').click()
  const sheet = page.getByTestId('page-ai-settings')
  await sheet.getByTestId('page-ai-publish').click()
  await expect(sheet.getByTestId('page-ai-error')).toContainText('Nothing was published')
  await expect(sheet.getByTestId('page-ai-unpublished')).toHaveCount(1)
})
