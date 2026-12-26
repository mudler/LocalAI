import { useEffect, useState } from 'react'
import { CUSTOM_PROFILE, readProfile, resolveProfile } from '../../../utils/engineSettings'
import { memoryChange, profileFit } from '../../../utils/runtimeMemory'
import { formatBytes } from '../../../utils/format'

// The key of the memory estimate of the values as they are now.
export const NOW = '__now'

// The state of one exclusive choice over a set of profiles: the rows, the
// one that is current, whether each fits, its memory change and the pick.
//
// noMemory: the set changes no memory figure, so no estimate is shown. mode
// is the drafting mode the values show, for profiles that pick one.
// memoryFor: (profile) => change in the form of memoryChange, or null, for a
// set whose memory is not in the estimate (the prompt cache). hostMemory: the
// system memory in bytes, for a profile with a floor on it (minHostMemory).
export function useProfileSet({
  t, set, schema, values, kind, profiles, onPick, readOnly, estimates, hasEstimate,
  customInChoice = false, customWords = '', memory = 0, fraction = 1, noMemory = false, mode, showNote = null, memoryFor = null,
  hostMemory = 0,
}) {
  const [customPicked, setCustomPicked] = useState(false)
  const held = readProfile(schema, values, { set, kind, mode })
  const current = customPicked ? CUSTOM_PROFILE : held
  // An edit or an undo that lands on a profile shows that profile again.
  useEffect(() => { setCustomPicked(false) }, [held])
  const pre = set ? 'c' : 'b'
  const now = estimates.answers[NOW]

  const fits = {}
  for (const p of profiles) {
    fits[p.id] = noMemory ? { state: 'ok', tight: false }
      : set
      ? profileFit(p, kind, memory, fraction, { plain: estimates.answers[`c:${p.id}`], tight: estimates.answers[`t:${p.id}`], now }, hostMemory)
      : { state: 'ok', tight: false }
  }

  const name = (p) => t(`engineSettings.profiles.${p.id}.name`, { defaultValue: p.name })
  // The choice uses short labels (8, 16, 32+) so four fit a phone.
  const short = (p) => t(`engineSettings.profiles.${p.id}.short`, { defaultValue: name(p) })
  const text = (p) => t(`engineSettings.profiles.${p.id}.text`, { defaultValue: p.description })
  const line = (p) => t(`engineSettings.profiles.${p.id}.line`, { defaultValue: text(p) })
  const rows = profiles.map(p => ({ id: p.id, name: name(p), short: short(p), text: text(p), line: line(p), profile: p }))
  if (customInChoice || current === CUSTOM_PROFILE) {
    const custom = t('engineSettings.quick.custom')
    const customText = customWords || t('engineSettings.quick.customText')
    rows.push({ id: CUSTOM_PROFILE, name: custom, short: custom, text: customText, line: customText })
  }

  const pick = (id) => {
    if (readOnly) return
    if (id === CUSTOM_PROFILE) { setCustomPicked(true); return }
    setCustomPicked(false)
    const p = profiles.find(x => x.id === id)
    if (!p || id === held || fits[id].state !== 'ok') return
    onPick(resolveProfile(p, kind, fits[id].tight))
  }

  // What a profile costs beside the current values: a signed size, or a
  // reason it cannot be picked. Nothing for the current profile, for a
  // change too small to matter, or while there is no estimate.
  const memoryOf = (row) => {
    if (row.id === CUSTOM_PROFILE) return null
    const fit = fits[row.id]
    if (fit.state === 'unsupported') return { kind: 'off', words: t('engineSettings.quick.unsupported') }
    if (fit.state === 'small') return { kind: 'off', words: t('engineSettings.quick.needs', { size: formatBytes(fit.need) }) }
    if (fit.state === 'nofit') return { kind: 'off', words: t('engineSettings.quick.noFit', { size: formatBytes(fit.need), limit: formatBytes(fit.limit) }) }
    // While a new estimate loads, the last answers stay, so the figures do not blink.
    if (noMemory || (row.id === held && !fit.warn)) return null
    const words = !memoryFor && (!hasEstimate || estimates.status === 'error')
      ? null
      : memoryWords(t, memoryFor ? memoryFor(row.profile) : memoryChange(now, estimates.answers[`${fit.tight ? 't' : pre}:${row.id}`]))
    if (!fit.warn) return words
    // Below its host RAM floor a profile stays selectable, with a warning.
    const warn = t('engineSettings.quick.hostWarn', { need: formatBytes(fit.warn.need), have: formatBytes(fit.warn.have) })
    return { ...(words || { kind: 'warn', words: '', full: '' }), warn }
  }

  return { rows, current, fits, pick, memoryOf, readOnly, customInChoice, kind, showNote }
}

// A memory change in the words of a choice, or null for no change.
export function memoryWords(t, change) {
  if (!change || change.kind === 'same') return null
  return {
    kind: change.kind,
    words: t(`engineSettings.quick.${change.kind}Short`, { size: change.text }),
    full: t(`engineSettings.quick.${change.kind}`, { size: change.text }),
  }
}
