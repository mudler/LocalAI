// Slots fixture, version 1. Hand-written in the compiled form an add-on build
// produces: no bare `react` import. It contributes to every host slot, with a
// contribution that throws and a style sheet that collides with host classes.
const state = (window.__slotsFixture = window.__slotsFixture || { events: [] })
const log = (name) => { state.events.push(name) }

export function createAddon(sdk) {
  const h = sdk.React.createElement
  const { Button } = sdk.ui
  const generation = sdk.generation
  log('create:' + generation)
  sdk.signal.addEventListener('abort', () => log('abort:' + generation))

  const props = (testid) => (p) => h('span', { className: 'fx-chip', 'data-testid': testid, 'data-props': JSON.stringify(p) }, testid)

  function NavChip() {
    const href = sdk.navigation.href('home')
    return h('a', {
      className: 'fx-chip', href, 'data-testid': 'fx-nav',
      onClick: (e) => { e.preventDefault(); sdk.navigation.navigate('home') },
    }, 'Slots home')
  }
  function SettingsCard() {
    return h('div', { className: 'fx-card', 'data-testid': 'fx-settings' },
      h('h2', null, 'Fixture setting'),
      h('p', null, 'Settings contributed by the slots fixture.'),
      h(Button, null, 'Fixture button'))
  }
  function BrokenChip() { throw new Error('fixture composer contribution failure') }
  function BrokenSection() { throw new Error('fixture settings contribution failure') }
  function ExplodePanel() { throw new Error('fixture dialog failure') }
  function InspectPanel(p) {
    return h('div', { 'data-testid': 'fx-inspect', 'data-props': JSON.stringify({ conversationId: p.conversationId, messageId: p.messageId, role: p.role }) },
      h('p', null, 'Inspecting message ' + p.messageId),
      h(Button, { onClick: p.close }, 'Done'))
  }
  function ApprovePanel(p) {
    return h('div', { 'data-testid': 'fx-approve' },
      h('p', null, 'This add-on asks the host to show a request.'),
      h(Button, { onClick: () => { p.close(); sdk.approvals.present('op-fixture-1') } }, 'Show the request'))
  }
  function PingCard(p) {
    return h('div', { className: 'fx-card', 'data-testid': 'fx-card' },
      h('p', null, 'Card for ' + p.tool + ': ' + p.effects.count + ' changes'),
      h(Button, { onClick: () => log('card-clicked') }, 'Card button'))
  }
  function SummaryResult(p) {
    const ctx = p.result && p.result.arguments && p.result.arguments.context
    return h('div', { className: 'fx-card', 'data-testid': 'fx-result-card' },
      h('p', null, 'Summary of ' + (ctx && ctx.conversationId)),
      h('p', null, 'tool ' + p.tool))
  }
  function Home() { return h('section', null, h('h2', null, 'Slots home')) }

  // The example Home widget. The host draws the frame and the title; the
  // component gets only its size, and reads, notifies and navigates with the
  // SDK of its add-on. The buttons are plain ones because the style sheet of
  // this fixture restyles the kit's buttons on purpose.
  function ExampleWidget({ size }) {
    const [answer, setAnswer] = sdk.React.useState('waiting')
    const [asked, setAsked] = sdk.React.useState(0)
    sdk.React.useEffect(() => {
      let live = true
      sdk.api.read({ arguments: { tool: 'ping' } })
        .then(() => { if (live) setAnswer('answered') }, () => { if (live) setAnswer('failed') })
      return () => { live = false }
    }, [asked])
    const words = { waiting: 'Asking the add-on…', answered: 'The add-on answered.', failed: 'The add-on did not answer.' }
    const button = (label, onClick) => h('button', { type: 'button', className: 'fx-button', onClick }, label)
    return h('div', { className: 'fx-widget', 'data-testid': 'fx-widget', 'data-size': size },
      h('p', { 'data-testid': 'fx-widget-answer' }, words[answer]),
      size !== 's' && h('p', { className: 'fx-muted' }, 'This content is drawn by the add-on, at size ' + size + '.'),
      size === 'l' && h('ul', null, ['First item', 'Second item', 'Third item', 'Fourth item'].map((it) => h('li', { key: it }, it))),
      h('div', { className: 'fx-widget-actions' },
        button('Open the add-on', () => sdk.navigation.navigate('home')),
        size !== 's' && button('Say hello', () => sdk.notify.success('Hello from the example widget')),
        size !== 's' && button('Ask again', () => { setAnswer('waiting'); setAsked((n) => n + 1) })))
  }
  function BrokenWidget() { throw new Error('fixture widget failure') }

  return {
    Component: Home,
    components: {
      ComposerChip: props('fx-composer-chip'),
      ExampleWidget, BrokenWidget,
      MessageChip: props('fx-message-chip'),
      NavChip, SettingsCard, BrokenChip, BrokenSection, ExplodePanel, InspectPanel, ApprovePanel, PingCard, SummaryResult,
      // Not in the manifest: the host must never draw these.
      Rogue: () => h('span', { 'data-testid': 'fx-rogue' }, 'ROGUE'),
    },
    registerSlot() { log('register-slot-called') },
    dispose() { log('dispose:' + generation) },
  }
}
