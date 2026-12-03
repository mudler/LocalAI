// The start of an automation: it gives what the trigger receives. Its fields
// come from the catalog (an add-on event), from the owner (a webhook) or are
// the built-in ones (a schedule, a file). It takes nothing and is never
// removed.
export default {
  kind: 'start',
  icon: 'bolt',
  label: 'automations.kinds.start',
  removable: false,
  fixedTitle: (ctx) => ctx.startTitle || '',
  ports: (_step, ctx) => ({ takes: [], gives: ctx.startFields || [] }),
}
