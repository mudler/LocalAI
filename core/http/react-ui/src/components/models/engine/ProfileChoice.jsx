// eslint-disable-next-line no-unused-vars
import { Callout, Segmented } from '../../ui'
import { CUSTOM_PROFILE } from '../../../utils/engineSettings'

// One choice of the quick setup: a label, the segmented choice with the
// memory change of each option, and one line about the option chosen. A
// caller that words the line itself passes it as `line`.
export default function ProfileChoice({ t, testId, title, state, line = null, hint = null }) {
  const { rows, current, fits, pick, memoryOf, readOnly, customInChoice, showNote } = state
  const labelId = `${testId}-label`
  const choice = rows.filter(r => r.id !== CUSTOM_PROFILE || customInChoice || current === CUSTOM_PROFILE)
  const memories = Object.fromEntries(rows.map(r => [r.id, memoryOf(r)]))
  const chosen = rows.find(r => r.id === current)
  const off = rows.filter(r => memories[r.id]?.kind === 'off')
  // Selectable options with a warning (a host RAM floor above this machine).
  const warned = rows.filter(r => memories[r.id]?.warn)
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
            const delta = mem && (mem.kind === 'more' || mem.kind === 'less')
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
        {(line ?? chosen?.line) && <p className="rt-quick__line" data-testid={`${testId}-line`}>{line ?? chosen.line}</p>}
        {hint}
        {off.map(r => (
          <p className="text-meta rt-quick__off" key={r.id}>
            <span className="rt-quick__off-name">{r.name}</span>
            <span data-testid={`${testId}-mem-${r.id}`}>{memories[r.id].words}</span>
          </p>
        ))}
        {warned.map(r => (
          <p className="text-meta rt-quick__off" key={`w-${r.id}`}>
            <span className="rt-quick__off-name">{r.name}</span>
            <span data-testid={`${testId}-warn-${r.id}`}>{memories[r.id].warn}</span>
          </p>
        ))}
        {note && <Callout tone="info" testId={`${testId}-note`}>{note}</Callout>}
      </div>
    </div>
  )
}
