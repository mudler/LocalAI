import { placeholderInputs } from '../placeholders.js'

// A Send to Inbox step: a row in the owner's Inbox. It takes each {name} of
// its title and message, and gives nothing.
export default {
  kind: 'inbox',
  icon: 'inbox',
  label: 'automations.kinds.inbox',
  create: () => ({ config: { title: '', message: '' } }),
  ports: (step) => ({ takes: placeholderInputs([], step.config?.title, step.config?.message), gives: [] }),
}
