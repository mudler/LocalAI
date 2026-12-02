// The review of the changes that wait, and the equivalent command line.
import { useEffect, useId, useState } from 'react'
import { Button, Callout, Segmented } from '@localai/ui-kit'
import { serverSetting } from '../../core/serverSettings'
import type { CommandPreview, ServerSettingsChanges, ServerSettingsView } from '../../shared/types'
import { useBridge } from '../bridge'
import { Dialog } from '../Dialog'
import { Code, CopyButton } from '../parts'
import { describeValue, problemText, warningText, type Protection } from '../serverSettingsModel'
import { S } from '../strings'

export interface Change {
  key: string
  label: string
  from: string
  to: string
  undo: () => void
}

/** The rows of the review for the server settings drafts. */
export function serverChanges(view: ServerSettingsView, drafts: ServerSettingsChanges, protection: Protection, undo: (flag: string) => void): (Change & { problem?: string; warning?: string })[] {
  return Object.entries(drafts).map(([flag, next]) => {
    const s = serverSetting(flag)!
    return {
      key: flag,
      label: s.label,
      from: describeValue(s, s.option.secret ? (view.secretsSet.includes(flag) ? '' : undefined) : view.values[flag]),
      to: describeValue(s, next),
      undo: () => undo(flag),
      problem: problemText(s, view, drafts),
      warning: warningText(s, view, drafts, protection),
    }
  })
}

export function ReviewSheet({ changes, applyLabel, applyDisabled, onApply, onClose }: {
  changes: (Change & { problem?: string; warning?: string })[]
  applyLabel: string
  applyDisabled: boolean
  onApply: () => void
  onClose: () => void
}) {
  const id = useId()
  return (
    <Dialog title={S.server.reviewTitle} titleId={id} onClose={onClose} className="lnr-sheet" testId="review-sheet">
      <div className="lnr-sheet__body">
        {changes.map((c) => (
          <div key={c.key} className="lnr-field">
            <div className="lnr-grow">
              <strong className="lnr-field__label">{c.label}</strong>
              <div className="dk-small"><span className="dk-muted">{c.from}</span> → <strong>{c.to}</strong></div>
              {c.problem && <div className="lnr-setting__note lnr-setting__note--error">{c.problem}</div>}
              {c.warning && <div className="lnr-setting__note lnr-setting__note--warn">{c.warning}</div>}
            </div>
            <Button size="sm" variant="ghost" aria-label={`${S.server.undo}: ${c.label}`} onClick={c.undo}>{S.server.undo}</Button>
          </div>
        ))}
        <Callout tone="info" title={S.server.reviewNote} />
      </div>
      <div className="lnr-row lnr-actions">
        <span className="lnr-grow" />
        <Button onClick={onClose}>{S.server.keepEditing}</Button>
        <Button variant="primary" disabled={applyDisabled} onClick={onApply}>{applyLabel}</Button>
      </div>
    </Dialog>
  )
}

export function CommandSheet({ drafts, onClose }: { drafts: ServerSettingsChanges; onClose: () => void }) {
  const b = useBridge()
  const id = useId()
  const [tab, setTab] = useState<'launcher' | 'terminal'>('launcher')
  const [preview, setPreview] = useState<CommandPreview>()
  useEffect(() => {
    let live = true
    void b.previewServerCommand?.(drafts).then((p) => live && setPreview(p)).catch(() => undefined)
    return () => {
      live = false
    }
  }, [b, drafts])
  const text = preview?.[tab] ?? ''
  return (
    <Dialog title={S.server.cmdTitle} titleId={id} onClose={onClose} className="lnr-sheet" testId="command-sheet">
      <p className="dk-small dk-muted">{S.server.cmdNote}</p>
      <div className="lnr-sheet__body">
        <Segmented mode="radio" label={S.server.cmdTitle} value={tab} onChange={(v) => setTab(v as 'launcher' | 'terminal')} options={[{ id: 'launcher', label: S.server.cmdTabs.launcher }, { id: 'terminal', label: S.server.cmdTabs.terminal }]} />
        <Code label={S.server.cmdTitle}>{text}</Code>
        {tab === 'terminal' && <Callout tone="warn" title={S.server.cmdTerminalNote} />}
        {tab === 'launcher' && preview && Object.keys(preview.runtime).length > 0 && (
          <>
            <h3 className="dk-small">{S.server.cmdRuntime}</h3>
            <p className="dk-small dk-muted">{S.server.cmdRuntimeNote}</p>
            <Code label={S.server.cmdRuntime}>{JSON.stringify(preview.runtime, null, 2)}</Code>
          </>
        )}
        {preview && preview.system.length > 0 && (
          <>
            <h3 className="dk-small">{S.server.cmdSystem}</h3>
            <Code>{preview.system.map((n) => `${n}=••••••••`).join('\n')}</Code>
          </>
        )}
        {preview && preview.variables.length > 0 && (
          <>
            <h3 className="dk-small">{S.server.cmdVariables}</h3>
            <Code>{preview.variables.map((n) => `${n}=••••••••`).join('\n')}</Code>
          </>
        )}
      </div>
      <div className="lnr-row lnr-actions">
        <span className="lnr-grow" />
        <Button onClick={onClose}>{S.server.close}</Button>
        <CopyButton label={S.server.copy} copied={S.server.copied} size="md" variant="secondary" onCopy={() => b.copyText(text)} />
      </div>
    </Dialog>
  )
}
