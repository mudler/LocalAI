import { useEffect, useState } from 'react'
import { CUSTOM_PROFILE } from '../../../utils/engineSettings'
import { addChanges, memoryChange, promptCacheChange } from '../../../utils/runtimeMemory'
import { contextKnown, heldBehavior, withBehavior } from '../../../utils/behaviors'
import { NOW, memoryWords } from './useProfileSet'

// The key of the memory estimate of a behavior.
export const behaviorKey = (id) => `bh:${id}`

// The state of the Behavior choice, in the shape of useProfileSet, so
// ProfileChoice draws it like the other sets. A behavior is refused when one
// of its picks is refused by its set (sets: { set: state of useProfileSet }).
// A behavior whose context is not known yet (contextKnown) stays offered,
// with a note that it keeps the context size as it is.
// Its memory figure is the estimate of the values it gives plus the change of
// the prompt cache.
//
//   opts     { kind, rows, modelMax, tight } for utils/behaviors.js
//   autoMiB  the prompt cache size Automatic picked on the loaded model, or null
export function useBehaviorSet({
  t, schema, values, opts, sets, onPick, readOnly, estimates, hasEstimate, autoMiB = null,
}) {
  const [customPicked, setCustomPicked] = useState(false)
  const behaviors = schema.behaviors || []
  const held = heldBehavior(schema, values, opts)?.id || CUSTOM_PROFILE
  const current = customPicked ? CUSTOM_PROFILE : held
  useEffect(() => { setCustomPicked(false) }, [held])
  const now = estimates.answers[NOW]

  const fits = {}
  for (const b of behaviors) {
    const refused = Object.entries(b.picks).map(([set, id]) => sets[set]?.fits?.[id]).find(f => f && f.state !== 'ok')
    fits[b.id] = refused || { state: 'ok', tight: false }
  }

  const word = (b, key, fallback) => t(`engineSettings.behaviors.${b.id}.${key}`, { defaultValue: fallback })
  const rows = behaviors.map(b => {
    const name = word(b, 'name', b.name)
    const text = word(b, 'text', b.description)
    return { id: b.id, name, short: name, text, line: text, profile: b }
  })
  const custom = t('engineSettings.quick.custom')
  rows.push({ id: CUSTOM_PROFILE, name: custom, short: custom, text: t('engineSettings.behavior.customText'), line: t('engineSettings.behavior.customText') })

  const pick = (id) => {
    if (readOnly) return
    if (id === CUSTOM_PROFILE) { setCustomPicked(true); return }
    setCustomPicked(false)
    const b = behaviors.find(x => x.id === id)
    if (!b || id === held || fits[id].state !== 'ok') return
    onPick({ id: b.id, name: b.name, behavior: b, opts, settings: {}, profile: false })
  }

  const memoryOf = (row) => {
    if (row.id === CUSTOM_PROFILE) return null
    const fit = fits[row.id]
    if (fit.state !== 'ok') return { kind: 'off', words: fit.state === 'unsupported' ? t('engineSettings.quick.unsupported') : t('engineSettings.behavior.refused') }
    // Without the trained context the behavior writes no context size: say so
    // on the row, also when it is the current one.
    const warn = contextKnown(row.profile, opts.modelMax) ? '' : t('engineSettings.behavior.contextUnknown')
    if (row.id === held) return warn ? { kind: 'warn', words: '', full: '', warn } : null
    const estimate = hasEstimate && estimates.status !== 'error' ? memoryChange(now, estimates.answers[behaviorKey(row.id)]) : null
    const cache = promptCacheChange(schema, values, withBehavior(schema, values, row.profile, opts), autoMiB)
    const words = memoryWords(t, addChanges(estimate, cache))
    return warn ? { ...(words || { kind: 'warn', words: '', full: '' }), warn } : words
  }

  return { rows, current, fits, pick, memoryOf, readOnly, customInChoice: true, kind: opts.kind, showNote: () => false }
}
