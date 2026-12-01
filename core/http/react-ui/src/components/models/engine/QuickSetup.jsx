import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Button, Callout, Segmented } from '../../ui'
import {
  CONCURRENCY_SET, CUSTOM_PROFILE, DRAFTING_SET, MEMORY_KINDS, PLACEMENT_SET, readCombined, readProfile, resolveProfile, withProfile,
} from '../../../utils/engineSettings'
import { modeAvailable, modelFacts, shownDraftMode } from '../../../utils/drafting'
import {
  estimateBody, memoryChange, memoryKind, memoryNow, profileFit, tokensPerStream,
} from '../../../utils/runtimeMemory'
import { formatBytes } from '../../../utils/format'
import Icon from '../../Icon'
import { useRuntimeEstimates } from '../../../hooks/useRuntimeEstimates'
import { useHostMemory } from '../../../hooks/useHostMemory'
import { useStoredChoice } from '../../../hooks/useStoredChoice'

const NOW = '__now'
const KIND_KEY = 'localai.runtime.memoryKind'

// Quick setup: the exclusive profiles of the engine as up to four choices,
// the placement (Auto, the recommended default, or Custom), the batch
// (Balanced, Long prompts), the concurrency (Default, 8, 16, 32+ streams) and
// the drafting (Off, Chat, Code, MTP), plus Custom for the fields below. Each choice shows the profile the values
// hold, so a file saved with one opens on it. Each profile shows how much more
// or less memory it needs than the current values, from the VRAM estimate of
// the server; nothing is applied until the person picks one.
//
// The values of a profile depend on the memory kind of the host (unified,
// discrete or no GPU): the server detects it, the person can override it, and
// the decision table in the schema gives the values of each kind.
//
//   schema     the normalized schema (profiles, concurrency, memory, estimate)
//   model      the model name, for the estimate
//   values     the editor's flat values
//   onPick     (preset) => void; applies a profile or an advice like a preset
//   readOnly   draw the choices without any way to change them
//   draftPending  the drafting mode picked and waiting for its draft model file
export default function QuickSetup({ schema, model, values, onPick, readOnly = false, draftPending = null }) {
  const { t } = useTranslation('modelEditor')
  const host = useHostMemory()
  const [override, setOverride] = useStoredChoice(KIND_KEY, '', ['', ...MEMORY_KINDS])
  const { kind, source } = memoryKind(schema, host, override)
  // The host's memory size describes the detected kind only.
  const memory = host && host.kind === kind ? Number(host.total) || 0 : 0
  const fraction = schema.memory?.fitFraction || 1

  const bodies = useMemo(() => {
    const out = { [NOW]: estimateBody(schema, model, values) }
    for (const p of schema.profiles) out[`b:${p.id}`] = estimateBody(schema, model, withProfile(schema, values, resolveProfile(p, kind)))
    for (const p of schema.concurrency) {
      out[`c:${p.id}`] = estimateBody(schema, model, withProfile(schema, values, resolveProfile(p, kind)))
      const tight = resolveProfile(p, kind, true)
      if (tight.tight) out[`t:${p.id}`] = estimateBody(schema, model, withProfile(schema, values, tight))
    }
    return out
  }, [schema, model, values, kind])
  const estimates = useRuntimeEstimates(bodies)
  const now = estimates.answers[NOW]
  const nowWords = memoryNow(now)
  const hasEstimate = Boolean(bodies[NOW])

  const advice = (schema.memory?.advice || []).filter(a => a.kind === kind).map(a => {
    const c = schema.combined.find(x => x.id === a.control)
    if (!c || !a.avoid.includes(readCombined(schema, values, c))) return null
    const choice = c.choices.find(ch => ch.value === a.value)
    return choice ? { advice: a, combined: c, choice } : null
  }).filter(Boolean)

  // Auto writes nothing, so it changes no memory figure the editor can know:
  // llama.cpp decides at load time.
  const placement = useProfileSet({
    t, set: PLACEMENT_SET, schema, values, kind, profiles: schema.placementProfiles || [], estimates, hasEstimate,
    customInChoice: true, onPick, readOnly, noMemory: true,
  })
  const batch = useProfileSet({ t, set: '', schema, values, kind, profiles: schema.profiles, estimates, hasEstimate, customInChoice: true, onPick, readOnly })
  const conc = useProfileSet({
    t, set: CONCURRENCY_SET, schema, values, kind, profiles: schema.concurrency, estimates, hasEstimate,
    memory, fraction, onPick, readOnly,
  })
  // The model's own estimate says whether it has an MTP head.
  const facts = modelFacts(now)
  const draftMode = shownDraftMode(schema, values, facts, draftPending)
  // As in the Drafting section, a profile whose mode the model cannot run
  // (MTP without an MTP head) is offered only when the file already uses it.
  const draftOffered = (schema.draftProfiles || []).filter(p => {
    const m = schema.drafting?.modes.find(x => x.id === p.draftMode)
    return p.draftMode === draftMode || (Boolean(m) && modeAvailable(m, facts))
  })
  const drafting = useProfileSet({
    t, set: DRAFTING_SET, schema, values, kind, profiles: draftOffered, estimates, hasEstimate,
    onPick: (p) => onPick({ ...p, facts }), readOnly, noMemory: true, mode: draftMode,
    // "Pick the draft model" only while the mode waits for its file.
    showNote: (p) => draftPending === p.draftMode,
  })
  const context = now?.runtime?.context_length
  const kindInfo = schema.memory?.kinds.find(x => x.kind === kind)

  return (
    <div className="rt-quick" data-testid="rt-quick">
      <div className="rt-quick__top">
        <h3 className="rt-quick__heading">{t('engineSettings.quick.title')}</h3>
        {schema.memory && (
          <MemoryLine t={t} schema={schema} host={host} kind={kind} source={source}
            override={override} onOverride={setOverride} />
        )}
      </div>

      {schema.placementProfiles?.length > 0 && (
        <ProfileChoice t={t} testId="rt-place" title={t('engineSettings.quick.placement')} state={placement} />
      )}
      <ProfileChoice t={t} testId="rt-quick" title={t('engineSettings.quick.batch')} state={batch} />
      {schema.concurrency.length > 0 && (
        <ProfileChoice t={t} testId="rt-conc" title={t('engineSettings.quick.concurrency')} state={conc} />
      )}
      {schema.draftProfiles?.length > 0 && (
        <ProfileChoice t={t} testId="rt-drafting" title={t('engineSettings.quick.drafting')} state={drafting} />
      )}

      {hasEstimate && nowWords && (
        <p className="rt-quick__now" data-testid="rt-quick-now">
          <span className="rt-quick__now-label">{t('engineSettings.quick.nowLabel')}</span>
          <span>{t('engineSettings.quick.nowShort', { ...nowWords, context: Number(nowWords.context || 0).toLocaleString() })}</span>
          <span className="text-meta" title={nowWords.approximate ? t('engineSettings.quick.approximate') : undefined}>
            {nowWords.approximate ? t('engineSettings.quick.approximateShort') : t('engineSettings.quick.estimateShort')}
          </span>
        </p>
      )}
      {hasEstimate && estimates.status === 'error' && (
        <p className="text-meta rt-quick__now" data-testid="rt-quick-error">{t('engineSettings.quick.failed')}</p>
      )}

      {advice.map(({ advice: a, combined: c, choice }) => {
        const label = t(`engineSettings.choices.${c.id}.${choice.value}`, { defaultValue: choice.label })
        return (
          <Callout
            key={a.id} tone="warn" testId={`rt-advice-${a.id}`}
            actions={readOnly ? null : (
              <Button size="sm" onClick={() => onPick({ id: a.id, name: label, settings: choice.set, profile: false })} data-testid={`rt-advice-${a.id}-fix`}>
                {t('engineSettings.memory.useValue', { value: label })}
              </Button>
            )}
          >
            {t(`engineSettings.memory.advice.${a.id}`, { defaultValue: a.doc })}
          </Callout>
        )
      })}

      <details className="rt-quick__more" data-testid="rt-quick-details">
        <summary className="rt-quick__summary" data-testid="rt-quick-details-toggle">
          <Icon name="chevron-right" className="rt-group__chevron" />
          {t('engineSettings.quick.compare')}
        </summary>
        <div className="rt-quick__compare">
          {kindInfo && (
            <p className="text-meta rt-quick__kind-doc" data-testid="rt-memory-doc">
              {t(`engineSettings.memory.kinds.${kind}.doc`, { defaultValue: kindInfo.doc || '' })}
            </p>
          )}
          {schema.placementProfiles?.length > 0 && (
            <ProfileTable t={t} testId="rt-place" title={t('engineSettings.quick.placement')} state={placement} />
          )}
          <ProfileTable t={t} testId="rt-quick" title={t('engineSettings.quick.batch')} state={batch} />
          {schema.concurrency.length > 0 && (
            <>
              <ProfileTable t={t} testId="rt-conc" title={t('engineSettings.quick.concurrency')} state={conc} context={context} />
              <p className="text-meta rt-quick__kind-doc" data-testid="rt-conc-shared">{t('engineSettings.quick.shared')}</p>
            </>
          )}
          {schema.draftProfiles?.length > 0 && (
            <ProfileTable t={t} testId="rt-drafting" title={t('engineSettings.quick.drafting')} state={drafting} />
          )}
        </div>
      </details>
    </div>
  )
}

// One line that says which memory kind the setups use, with a choice to
// override what the server detected.
// eslint-disable-next-line no-unused-vars
function MemoryLine({ t, schema, host, kind, source, override, onOverride }) {
  const kindLabel = (k) => {
    const info = schema.memory.kinds.find(x => x.kind === k)
    return t(`engineSettings.memory.kinds.${k}.label`, { defaultValue: info?.label || k })
  }
  let line
  if (source === 'detected') {
    line = host.device
      ? t('engineSettings.memory.detectedDevice', { kind: kindLabel(kind), device: host.device, size: host.total ? formatBytes(host.total) : '?' })
      : t('engineSettings.memory.detected', { kind: kindLabel(kind), size: host.total ? formatBytes(host.total) : '?' })
  } else if (source === 'override') {
    line = t('engineSettings.memory.chosen', { kind: kindLabel(kind) })
  } else {
    line = t('engineSettings.memory.unknown', { kind: kindLabel(kind) })
  }
  return (
    <div className="rt-quick__memory" data-testid="rt-memory">
      <Icon name="cpu" className="rt-quick__memory-icon" />
      <span className="rt-quick__memory-line" data-testid="rt-memory-line">{line}</span>
      <span className="dk-select-wrap dk-select-wrap--sm">
        <select
          className="dk-select"
          aria-label={t('engineSettings.memory.label')}
          value={override}
          onChange={e => onOverride(e.target.value)}
          data-testid="rt-memory-kind"
        >
          <option value="">{host?.kind ? t('engineSettings.memory.auto', { kind: kindLabel(host.kind) }) : t('engineSettings.memory.autoUnknown')}</option>
          {schema.memory.kinds.map(k => <option key={k.kind} value={k.kind}>{kindLabel(k.kind)}</option>)}
        </select>
      </span>
    </div>
  )
}

// The state of one exclusive choice over a set of profiles: the rows, the
// one that is current, whether each fits, its memory change and the pick.
//
// noMemory: the set changes no memory figure, so no estimate is shown. mode
// is the drafting mode the values show, for profiles that pick one.
function useProfileSet({
  t, set, schema, values, kind, profiles, onPick, readOnly, estimates, hasEstimate,
  customInChoice = false, memory = 0, fraction = 1, noMemory = false, mode, showNote = null,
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
      ? profileFit(p, kind, memory, fraction, { plain: estimates.answers[`c:${p.id}`], tight: estimates.answers[`t:${p.id}`], now })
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
    const customText = t('engineSettings.quick.customText')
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
    if (noMemory || !hasEstimate || row.id === held || estimates.status === 'error') return null
    const change = memoryChange(now, estimates.answers[`${fit.tight ? 't' : pre}:${row.id}`])
    if (!change || change.kind === 'same') return null
    return {
      kind: change.kind,
      words: t(`engineSettings.quick.${change.kind}Short`, { size: change.text }),
      full: t(`engineSettings.quick.${change.kind}`, { size: change.text }),
    }
  }

  return { rows, current, fits, pick, memoryOf, readOnly, customInChoice, kind, showNote }
}

// One choice of the quick setup: a label, the segmented choice with the
// memory change of each option, and one line about the option chosen.
// eslint-disable-next-line no-unused-vars
function ProfileChoice({ t, testId, title, state }) {
  const { rows, current, fits, pick, memoryOf, readOnly, customInChoice, showNote } = state
  const labelId = `${testId}-label`
  const choice = rows.filter(r => r.id !== CUSTOM_PROFILE || customInChoice)
  const memories = Object.fromEntries(rows.map(r => [r.id, memoryOf(r)]))
  const chosen = rows.find(r => r.id === current)
  const off = rows.filter(r => memories[r.id]?.kind === 'off')
  const chosenProfile = rows.find(r => r.id === current)?.profile
  const noted = current !== CUSTOM_PROFILE && (!showNote || (chosenProfile && showNote(chosenProfile)))
  const note = noted ? t(`engineSettings.profiles.${current}.note`, { defaultValue: '' }) : ''

  return (
    <div className="rt-quick__set" data-testid={`${testId}-set`}>
      <span className="rt-quick__title" id={labelId}>{title}</span>
      <div className="rt-quick__control">
        <Segmented
          mode="radio"
          labelledBy={labelId}
          value={current}
          options={choice.map(r => {
            const mem = memories[r.id]
            const delta = mem && mem.kind !== 'off'
              ? (
                <span className={`rt-quick__delta rt-quick__delta--${mem.kind}`} title={mem.full} data-testid={`${testId}-mem-${r.id}`}>
                  <span aria-hidden="true">{mem.words}</span>
                  <span className="dk-sr-only">{mem.full}</span>
                </span>
              )
              : undefined
            return { id: r.id, label: r.short, count: delta, disabled: readOnly || (r.profile && fits[r.id].state !== 'ok') }
          })}
          onChange={pick}
          itemTestId={`${testId}-`}
          testId={`${testId}-choice`}
        />
        {chosen && <p className="rt-quick__line" data-testid={`${testId}-line`}>{chosen.line}</p>}
        {off.map(r => (
          <p className="text-meta rt-quick__off" key={r.id}>
            <span className="rt-quick__off-name">{r.name}</span>
            <span data-testid={`${testId}-mem-${r.id}`}>{memories[r.id].words}</span>
          </p>
        ))}
        {note && <Callout tone="info" testId={`${testId}-note`}>{note}</Callout>}
      </div>
    </div>
  )
}

// The comparison of one set: a row per profile with what it does, who it
// suits and what it changes on this kind of memory. The current row is marked.
// eslint-disable-next-line no-unused-vars
function ProfileTable({ t, testId, title, state, context }) {
  const { rows, current, fits } = state
  return (
    <div className="rt-quick__table">
      <span className="dk-eyebrow">{title}</span>
      <ul className="rt-quick__list">
        {rows.map(r => {
          const p = r.profile
          const share = p?.streams ? tokensPerStream(context, p.streams) : null
          const kindNote = p?.memory?.[state.kind]?.note
            ? t(`engineSettings.profiles.${p.id}.memory.${state.kind}`, { defaultValue: p.memory[state.kind].note })
            : ''
          const tight = p && fits[p.id].tight && fits[p.id].state === 'ok'
          return (
            <li key={r.id} className={r.id === current ? 'rt-quick__row rt-quick__row--current' : 'rt-quick__row'} data-testid={`${testId}-row-${r.id}`}>
              <span className="rt-quick__name">{r.name}</span>
              <span className="rt-quick__text">
                {r.text}
                {p?.bestFor && (
                  <span className="rt-quick__meta" data-testid={`${testId}-best-${r.id}`}>
                    {t('engineSettings.quick.bestFor', { use: t(`engineSettings.profiles.${p.id}.bestFor`, { defaultValue: p.bestFor }) })}
                  </span>
                )}
                {share !== null && (
                  <span className="rt-quick__meta" data-testid={`${testId}-share-${r.id}`}>
                    {t('engineSettings.quick.share', { tokens: share.toLocaleString() })}
                  </span>
                )}
                {(kindNote || tight) && (
                  <span className="rt-quick__meta" data-testid={`${testId}-kind-${r.id}`}>
                    {tight ? t('engineSettings.quick.tight') : kindNote}
                  </span>
                )}
              </span>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
