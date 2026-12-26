import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Button, Callout } from '../../ui'
import {
  BATCH_SET, CONCURRENCY_SET, CUSTOM_PROFILE, DRAFTING_SET, MEMORY_KINDS, PLACEMENT_SET, PROMPT_CACHE_SET,
  readCombined, readSlots, resolveProfile, slotsProfile, withProfile,
} from '../../../utils/engineSettings'
import { modeOffered, modelFacts, shownDraftMode } from '../../../utils/drafting'
import { estimateBody, memoryChange, memoryKind, memoryNow, promptCacheChange, tokensPerStream } from '../../../utils/runtimeMemory'
import { withBehavior } from '../../../utils/behaviors'
import { autoPromptCacheMiB } from '../../../utils/engineDefaults'
import { formatBytes } from '../../../utils/format'
import Icon from '../../Icon'
import { useRuntimeEstimates } from '../../../hooks/useRuntimeEstimates'
import { useHostMemory } from '../../../hooks/useHostMemory'
import { useStoredChoice } from '../../../hooks/useStoredChoice'
import { useLoadedModel } from '../../../hooks/useLoadedModel'
import { allOff, plainUpstreamPreset, rowApplies } from '../../../utils/speedRows'
// eslint-disable-next-line no-unused-vars
import ProfileChoice from './ProfileChoice'
// eslint-disable-next-line no-unused-vars
import CustomSlots from './CustomSlots'
import { NOW, useProfileSet } from './useProfileSet'
import { behaviorKey, useBehaviorSet } from './useBehaviorSet'
// eslint-disable-next-line no-unused-vars
import SpeedRow from './SpeedRow'
// eslint-disable-next-line no-unused-vars
import AdvancedSwitches from './AdvancedSwitches'

const KIND_KEY = 'localai.runtime.memoryKind'

// Quick setup: the exclusive profiles of the engine as choices: the
// behavior (a bundle of one choice of several sets, utils/behaviors.js), the
// placement (Auto, the recommended default, or Custom), the batch (Balanced,
// Long prompts), the concurrency (Default, 8, 16, 32+ streams), the prompt
// cache (Off, Automatic, Large), then the
// speed rows (faster prompts, faster replies with the drafting choice under
// it, larger than memory), each Off, Automatic or Maximum, plus Custom for
// the fields below. The single speed switches are one fold at the end. Each
// choice shows the profile the values hold, so a file saved with one opens on it. Each profile shows how much more
// or less memory it needs than the current values, from the VRAM estimate of
// the server; nothing is applied until the person picks one.
//
// The values of a profile depend on the memory kind of the host (unified,
// discrete or no GPU): the server detects it, the person can override it, and
// the decision table in the schema gives the values of each kind.
//
//   lead       drawn first, above the profiles (the context size)
//   schema     the normalized schema (profiles, concurrency, memory, estimate)
//   model      the model name, for the estimate
//   values     the editor's flat values
//   onPick     (preset) => void; applies a profile or an advice like a preset
//   readOnly   draw the choices without any way to change them
//   draftPending  the drafting mode picked and waiting for its draft model file
//   onWrite    (item, value) => void; writes one setting (the single switches)
//   onValidity (id, ok) => void
export default function QuickSetup({ lead, schema, model, values, onPick, onWrite, onValidity, readOnly = false, draftPending = null }) {
  const { t } = useTranslation('modelEditor')
  const host = useHostMemory()
  const [override, setOverride] = useStoredChoice(KIND_KEY, '', ['', ...MEMORY_KINDS])
  const { kind, source } = memoryKind(schema, host, override)
  // The host's memory size describes the detected kind only.
  const memory = host && host.kind === kind ? Number(host.total) || 0 : 0
  const fraction = schema.memory?.fitFraction || 1

  // The slot count typed in the Custom choice and not written yet.
  const [draftSlots, setDraftSlots] = useState(null)

  // What the loaded model says each speed step does on its hardware, and the
  // prompt cache size Automatic picked there.
  const { status: loadStatus, defaults: report, fit } = useLoadedModel(model)
  const speedRows = (schema.speedRows || []).filter(r => rowApplies(schema, values, r, report, fit))
  const autoMiB = autoPromptCacheMiB(report)
  // The trained context of the model, from the last estimate, for the
  // behavior that writes a long context.
  const [modelMax, setModelMax] = useState(0)
  const rowIds = speedRows.map(r => r.id).join(',')
  const behaviorOpts = useMemo(() => ({ kind, rows: rowIds ? rowIds.split(',') : [], modelMax }), [kind, rowIds, modelMax])

  const bodies = useMemo(() => {
    const out = { [NOW]: estimateBody(schema, model, values) }
    for (const b of schema.behaviors || []) out[behaviorKey(b.id)] = estimateBody(schema, model, withBehavior(schema, values, b, behaviorOpts))
    const typed = draftSlots ? slotsProfile(schema, draftSlots) : null
    if (typed) out['c:custom'] = estimateBody(schema, model, withProfile(schema, values, resolveProfile(typed, kind)))
    for (const p of schema.profiles) out[`b:${p.id}`] = estimateBody(schema, model, withProfile(schema, values, resolveProfile(p, kind)))
    for (const p of schema.concurrency) {
      out[`c:${p.id}`] = estimateBody(schema, model, withProfile(schema, values, resolveProfile(p, kind)))
      const tight = resolveProfile(p, kind, true)
      if (tight.tight) out[`t:${p.id}`] = estimateBody(schema, model, withProfile(schema, values, tight))
    }
    return out
  }, [schema, model, values, kind, draftSlots, behaviorOpts])
  const estimates = useRuntimeEstimates(bodies)
  const now = estimates.answers[NOW]
  const trained = Number(now?.model_max_context) || 0
  useEffect(() => { if (trained > 0) setModelMax(trained) }, [trained])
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
    memory, fraction, onPick, readOnly, customInChoice: schema.concurrency.length > 0 && Boolean(slotsProfile(schema, 1)),
    customWords: t('engineSettings.quick.slots.text'),
  })
  const cache = useProfileSet({
    t, set: PROMPT_CACHE_SET, schema, values, kind, profiles: schema.promptCache || [], estimates, hasEstimate,
    memory, fraction, onPick, readOnly, customInChoice: true, hostMemory: Number(host?.ram) || 0,
    memoryFor: (p) => promptCacheChange(schema, values, withProfile(schema, values, resolveProfile(p, kind)), autoMiB),
  })
  const behavior = useBehaviorSet({
    t, schema, values, sets: { [BATCH_SET]: batch, [CONCURRENCY_SET]: conc, [PROMPT_CACHE_SET]: cache },
    opts: { ...behaviorOpts, tight: (set, id) => set === CONCURRENCY_SET && Boolean(conc.fits[id]?.tight) },
    onPick, readOnly, estimates, hasEstimate, autoMiB,
  })
  const typedChange = draftSlots ? memoryChange(now, estimates.answers['c:custom']) : null
  const typedWords = typedChange && typedChange.kind !== 'same'
    ? t(`engineSettings.quick.${typedChange.kind}`, { size: typedChange.text })
    : ''
  // The model's own estimate says whether it has an MTP head.
  const facts = modelFacts(now)
  const draftMode = shownDraftMode(schema, values, facts, draftPending)
  // As in the Drafting section, a profile whose mode the model cannot run
  // (MTP without an MTP head) is offered only when the file already uses it.
  const draftOffered = (schema.draftProfiles || []).filter(p => {
    const m = schema.drafting?.modes.find(x => x.id === p.draftMode)
    return p.draftMode === draftMode || (Boolean(m) && modeOffered(schema, m, facts))
  })
  const drafting = useProfileSet({
    t, set: DRAFTING_SET, schema, values, kind, profiles: draftOffered, estimates, hasEstimate,
    onPick: (p) => onPick({ ...p, facts }), readOnly, noMemory: true, mode: draftMode,
    // "Pick the draft model" only while the mode waits for its file.
    showNote: (p) => draftPending === p.draftMode,
  })
  const plain = plainUpstreamPreset(schema)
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

      {lead}
      {schema.behaviors?.length > 0 && (
        <ProfileChoice t={t} testId="rt-behavior" title={t('engineSettings.quick.behavior')} state={behavior} />
      )}
      {schema.placementProfiles?.length > 0 && (
        <ProfileChoice t={t} testId="rt-place" title={t('engineSettings.quick.placement')} state={placement} />
      )}
      <ProfileChoice t={t} testId="rt-quick" title={t('engineSettings.quick.batch')} state={batch} />
      {schema.concurrency.length > 0 && (
        <ProfileChoice
          t={t} testId="rt-conc" title={t('engineSettings.quick.concurrency')} state={conc}
          hint={conc.current === CUSTOM_PROFILE && (
            <CustomSlots
              t={t} value={readSlots(schema, values)} readOnly={readOnly} change={typedWords}
              onDraft={setDraftSlots}
              onCommit={(n) => { setDraftSlots(null); onPick(resolveProfile(slotsProfile(schema, n), kind)) }}
            />
          )}
        />
      )}
      {schema.promptCache?.length > 0 && (
        <ProfileChoice t={t} testId="rt-cache" title={t('engineSettings.quick.promptCache')} state={cache} />
      )}

      {schema.speedRows?.length > 0 && (
        <div className="rt-speeds" role="group" aria-labelledby="rt-speeds-title" data-testid="rt-speeds">
          <div className="rt-speeds__head">
            <span className="rt-speeds__title" id="rt-speeds-title">{t('engineSettings.speed.title')}</span>
            {!readOnly && (
              <Button
                size="sm" variant="ghost" disabled={allOff(schema, values)}
                onClick={() => onPick({ ...plain, name: t('engineSettings.speed.plain') })}
                data-testid="rt-speed-plain"
              >
                {t('engineSettings.speed.plain')}
              </Button>
            )}
          </div>
          <p className={`rt-speeds__status${report?.devices.length ? '' : ' rt-speeds__status--none'}`} data-testid={report?.devices.length ? 'rt-detected' : 'rt-not-loaded'}>
            <Icon name={report?.devices.length ? 'cpu' : 'info'} />
            <span>{report?.devices.length
              ? t('engineSettings.patches.detected', { devices: report.devices.map(d => deviceWords(t, d)).join('; ') })
              : loadStatus === 'loaded' ? t('engineSettings.speed.noReport') : t('engineSettings.patches.notLoaded')}</span>
          </p>
          {speedRows.map(row => (
            <SpeedRow key={row.id} schema={schema} row={row} values={values} report={report} onPick={onPick} readOnly={readOnly}>
              {row.id === 'replies' && schema.draftProfiles?.length > 0 && (
                <div className="rt-speed__sub" data-testid="rt-speed-drafting">
                  <ProfileChoice t={t} testId="rt-drafting" title={t('engineSettings.quick.drafting')} state={drafting} />
                </div>
              )}
            </SpeedRow>
          ))}
        </div>
      )}
      {!schema.speedRows?.length && schema.draftProfiles?.length > 0 && (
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
          {schema.behaviors?.length > 0 && (
            <ProfileTable t={t} testId="rt-behavior" title={t('engineSettings.quick.behavior')} state={behavior} />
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
          {schema.promptCache?.length > 0 && (
            <ProfileTable t={t} testId="rt-cache" title={t('engineSettings.quick.promptCache')} state={cache} />
          )}
          {schema.draftProfiles?.length > 0 && (
            <ProfileTable t={t} testId="rt-drafting" title={t('engineSettings.quick.drafting')} state={drafting} />
          )}
        </div>
      </details>

      {schema.speedRows?.length > 0 && (
        <AdvancedSwitches
          schema={schema} values={values} report={report} onWrite={onWrite} onValidity={onValidity} readOnly={readOnly}
        />
      )}
    </div>
  )
}

// A detected device in words: its name, its memory kind and its generation.
function deviceWords(t, d) {
  const words = d.memory ? t(`engineSettings.patches.memory.${d.memory}`, { name: d.name }) : d.name
  return d.generation ? `${words} (${d.generation})` : words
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
  } else if (host?.cluster) {
    line = t('engineSettings.memory.cluster', { kind: kindLabel(kind) })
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
