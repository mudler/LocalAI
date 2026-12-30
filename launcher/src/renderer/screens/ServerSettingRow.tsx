// One server setting: label and help on the left, the control on the right.
// Markers appear only when they say something: a lock, a change that waits,
// a warning, a problem.
import { type UiSetting } from '../serverSettingsText'
import { useId, useState } from 'react'
import { Button, Segmented, Switch } from '@localai/ui-kit'
import { envName, isRuntime, isSecret } from '../../core/serverSettings'
import type { ServerSettingsChanges, ServerSettingsView } from '../../shared/types'
import { defaultText, enumValue, problemText, shownValue, switchOn, warningText, type Protection } from '../serverSettingsModel'
import { S } from '../strings'

export interface RowProps {
  setting: UiSetting
  view: ServerSettingsView
  drafts: ServerSettingsChanges
  protection: Protection
  showNames: boolean
  /** Holds a change as a draft; undefined drops the draft, null goes back to the default. */
  onDraft: (flag: string, value: string | null | undefined) => void
  /** Saves a runtime setting now. */
  onCommit: (flag: string, value: string | null) => void
}

export function ServerSettingRow({ setting: s, view, drafts, protection, showNames, onDraft, onCommit }: RowProps) {
  const id = useId()
  const [replacing, setReplacing] = useState(false)
  const lock = view.locked[s.flag]
  const owner = lock?.by === 'owner'
  const live = isRuntime(s)
  const saved = view.values[s.flag]
  const value = shownValue(s, view, drafts)
  const problem = problemText(s, view, drafts)
  const warning = warningText(s, view, drafts, protection)
  const waits = !live && drafts[s.flag] !== undefined
  const disabled = !!lock

  /** A choice (switch, option): a runtime one is saved at once, a startup one becomes a draft. */
  const choose = (next: string | null) => {
    if (live) onCommit(s.flag, next)
    else onDraft(s.flag, (next ?? undefined) === saved ? undefined : next)
  }
  /** Typing: always a draft first. */
  const type = (text: string) => {
    if (isSecret(s)) onDraft(s.flag, text === '' ? undefined : text)
    else onDraft(s.flag, text === (saved ?? '') ? undefined : text === '' ? null : text)
  }
  /** Leaving a field, or Enter: a runtime value is saved when it validates. */
  const commit = () => {
    if (!live || drafts[s.flag] === undefined || problem) return
    setReplacing(false)
    onCommit(s.flag, drafts[s.flag])
  }

  const described = `${id}-help`
  const common = {
    id: `${id}-control`,
    disabled,
    'aria-labelledby': `${id}-name`,
    'aria-describedby': described,
    'aria-invalid': problem ? true : undefined,
  }

  let control: React.ReactNode
  if (owner) {
    control = null
  } else if (s.type === 'bool') {
    const on = switchOn(s, value)
    control = (
      <>
        <span className="lnr-grow" />
        <Switch
          checked={on}
          disabled={disabled}
          labelledBy={`${id}-name`}
          describedBy={described}
          onChange={(next) => {
            const flagValue = String(s.inverted ? !next : next)
            choose(flagValue === (s.option.default ?? 'false') ? null : flagValue)
          }}
        />
      </>
    )
  } else if (s.type === 'enum') {
    const options = s.choices ?? []
    const current = enumValue(s, value)
    const pick = (v: string) => choose(v === enumValue(s, undefined) ? null : v)
    control =
      options.length <= 4 && options.map(([, l]) => l).join('').length <= 30 ? (
        <Segmented mode="radio" labelledBy={`${id}-name`} value={current} onChange={pick} options={options.map(([v, label]) => ({ id: v, label, disabled }))} />
      ) : (
        <span className="dk-select-wrap lnr-field__select">
          <select {...common} className="dk-select" value={current} onChange={(e) => pick(e.target.value)}>
            {options.map(([v, label]) => (
              <option key={v} value={v}>{label}</option>
            ))}
          </select>
        </span>
      )
  } else if (isSecret(s)) {
    const isSaved = view.secretsSet.includes(s.flag) && drafts[s.flag] !== null
    control =
      lock || (isSaved && !replacing && drafts[s.flag] === undefined) ? (
        <>
          <input {...common} className="dk-input dk-input--mono lnr-field__input" readOnly value="••••••••••••" aria-labelledby={undefined} aria-label={S.server.secretSaved(s.label)} />
          {!lock && <Button size="sm" onClick={() => setReplacing(true)}>{S.server.replace}</Button>}
          {!lock && <Button size="sm" variant="ghost" icon="trash" aria-label={S.server.remove(s.label)} onClick={() => (live ? onCommit(s.flag, null) : onDraft(s.flag, null))} />}
        </>
      ) : (
        <input
          {...common}
          className="dk-input dk-input--mono lnr-field__input"
          type="password"
          autoComplete="off"
          placeholder={S.server.notSet}
          value={drafts[s.flag] ?? ''}
          onChange={(e) => type(e.target.value)}
          onBlur={commit}
          onKeyDown={(e) => e.key === 'Enter' && commit()}
        />
      )
  } else if (s.type === 'list' || s.type === 'json') {
    control = (
      <textarea
        {...common}
        className="dk-textarea dk-input--mono lnr-field__input lnr-field__area"
        rows={2}
        spellCheck={false}
        placeholder={s.example ?? (s.type === 'list' ? S.server.onePerLine : defaultText(s))}
        value={value ?? ''}
        onChange={(e) => type(e.target.value)}
        onBlur={commit}
      />
    )
  } else {
    const d = defaultText(s)
    control = (
      <span className="lnr-field__unitwrap">
        <input
          {...common}
          className={`dk-input lnr-field__input${s.type === 'text' ? '' : ' dk-input--mono'}`}
          spellCheck={false}
          inputMode={s.type === 'int' ? 'numeric' : undefined}
          placeholder={d !== S.server.notSet ? S.server.default(d) : s.example ? `e.g. ${s.example}` : d}
          value={value ?? ''}
          onChange={(e) => type(e.target.value)}
          onBlur={commit}
          onKeyDown={(e) => e.key === 'Enter' && commit()}
        />
        {s.unit && <span className="dk-small dk-muted">{s.unit}</span>}
      </span>
    )
  }

  const hasValue = isSecret(s) ? false : value !== undefined && !lock
  return (
    <div className="lnr-field lnr-setting" data-setting={s.flag}>
      <div className="lnr-field__name">
        <span id={`${id}-name`} className="lnr-field__label">{s.label}</span>
        <span id={described} className="lnr-field__note">
          {s.help}
          {showNames && <code className="lnr-setting__names">--{s.flag}{envName(s) ? ` · ${envName(s)}` : ''}</code>}
        </span>
      </div>
      <div className="lnr-setting__side">
        <div className="lnr-setting__control">
          {control}
          {hasValue && s.type !== 'bool' && s.type !== 'enum' && (
            <Button size="sm" variant="ghost" aria-label={S.server.resetLabel(s.label)} onClick={() => choose(null)}>{S.server.reset}</Button>
          )}
        </div>
        {lock && <span className="lnr-setting__note dk-muted">{lock.by === 'system' ? S.server.lockedSystem : lock.by === 'variable' ? S.server.lockedVariable : S.server.lockedOwner}</span>}
        {!owner && waits && <span className="lnr-setting__note dk-muted">{S.server.afterRestart}</span>}
        {!owner && problem && <span className="lnr-setting__note lnr-setting__note--error" role="alert">{problem}</span>}
        {!owner && warning && <span className="lnr-setting__note lnr-setting__note--warn">{warning}</span>}
      </div>
    </div>
  )
}
