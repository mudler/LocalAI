import { placeholderInputs } from '../placeholders.js'
import { SEND_ACT, ownsSendAct } from '../sendAct.js'

// A Send message step: a text to an approved channel of one of the owner's
// connections. It takes each {name} of its text, and gives nothing.
export default {
  kind: 'send',
  icon: 'send',
  label: 'automations.kinds.send',
  create: () => ({ config: { connection: '', channel: '', text: '' } }),
  ports: (step) => ({ takes: placeholderInputs([], step.config?.text), gives: [] }),
  acts: () => [SEND_ACT],
  ownsAct: ownsSendAct,
}
