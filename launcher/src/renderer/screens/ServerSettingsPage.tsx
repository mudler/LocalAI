// A category of server settings, basic ones first and the advanced ones behind
// one disclosure per group, and the search over all of them.
import { uiSetting, type UiSetting } from '../serverSettingsText'
import { useState, type ReactNode } from 'react'
import { Button, Callout, EmptyState } from '@localai/ui-kit'
import { SERVER_SETTINGS_EXCLUDED, type SettingCategory } from '../../core/serverSettings'
import generated from '../../core/serverOptions.generated.json'
import { Card } from '../parts'
import { categorySettings, searchSettings, startupDrafts } from '../serverSettingsModel'
import { S } from '../strings'
import { ServerSettingRow, type RowProps } from './ServerSettingRow'

export type RowContext = Omit<RowProps, 'setting'>

export interface PageProps {
  context: RowContext
  /** Rows the launcher draws itself: bound and managed settings. */
  own: (s: UiSetting) => ReactNode | undefined
  /** The disclosed groups, by "category/group". */
  open: Record<string, boolean>
  onToggle: (key: string) => void
}

const rows = (list: UiSetting[], { context, own }: PageProps) =>
  list.map((s) => {
    const mine = own(s)
    if (mine !== undefined) return <div key={s.flag} data-setting={s.flag}>{mine}</div>
    return <ServerSettingRow key={s.flag} setting={s} {...context} />
  })

export function ServerSettingsPage({ category, before, after, ...props }: PageProps & { category: SettingCategory; before?: ReactNode; after?: ReactNode }) {
  const all = categorySettings(category)
  const basic = all.filter((s) => !s.group)
  const sections = [...new Set(all.flatMap((s) => (s.group ? [s.group] : [])))]
  const waiting = new Set([...Object.keys(startupDrafts(props.context.drafts))])
  return (
    <>
      {before}
      {basic.length > 0 && <Card>{rows(basic, props)}</Card>}
      {sections.length > 0 && <h3 className="dk-eyebrow lnr-section">{S.server.advancedGroups}</h3>}
      {sections.map((section) => {
        const list = all.filter((s) => s.group === section)
        const key = `${category}/${section}`
        // A group with something to fix or to apply cannot be folded away.
        const open = !!props.open[key] || list.some((s) => waiting.has(s.flag))
        return (
          <section key={section} className="dk-card dk-card--tight lnr-card lnr-group">
            <button type="button" className="lnr-group__head" aria-expanded={open} onClick={() => props.onToggle(key)}>
              <span aria-hidden="true">{open ? '▾' : '▸'}</span> {section}
              <span className="dk-small dk-muted lnr-group__count">{list.length}</span>
            </button>
            {open && rows(list, props)}
          </section>
        )
      })}
      {after}
    </>
  )
}

/** Options without a setting that a search names, so a person finds where they go. */
function excludedMatches(query: string): { env: string; why: string }[] {
  const words = query.toLowerCase().replaceAll(/--|localai_/g, '').split(/[\s_-]+/).filter(Boolean)
  return (generated as { flag: string; env?: string[] }[]).flatMap((o) => {
    const why = S.settingExcluded[SERVER_SETTINGS_EXCLUDED[o.flag]]
    const env = o.env?.[0]
    if (!why || !env) return []
    const hay = `${o.flag} ${env}`.toLowerCase().replaceAll(/[_-]/g, ' ')
    return words.length > 0 && words.every((w) => hay.includes(w)) ? [{ env, why }] : []
  })
}

export function ServerSearchResults({ query, onClear, onAddVariable, onGoTo, ...props }: PageProps & { query: string; onClear: () => void; onAddVariable: () => void; onGoTo: (flag: string) => void }) {
  const hits = searchSettings(query)
  const excluded = excludedMatches(query)
  const categories = [...new Set(hits.map((s) => s.category))]
  return (
    <>
      <p role="status" className="dk-muted">{S.server.results(hits.length, query)}</p>
      {categories.map((c) => {
        const list = hits.filter((s) => s.category === c)
        return (
          <Card key={c} title={S.server.categories[c][0]}>
            <div className="lnr-row">
              <span className="lnr-grow" />
              <button type="button" className="lnr-link" aria-label={S.server.openLabel(S.server.categories[c][0])} onClick={() => onGoTo(list[0].flag)}>{S.server.open}</button>
            </div>
            {rows(list, props)}
          </Card>
        )
      })}
      {excluded.length > 0 && (
        <Card title={S.server.envOnly}>
          {excluded.map((x) => (
            <div key={x.env} className="lnr-field">
              <div className="lnr-field__name">
                <code className="lnr-field__label">{x.env}</code>
                <span className="lnr-field__note">{x.why}</span>
              </div>
              <span className="lnr-grow" />
              <Button size="sm" onClick={onAddVariable}>{S.server.categories.env[0]}</Button>
            </div>
          ))}
        </Card>
      )}
      {hits.length === 0 && excluded.length === 0 && (
        <>
          <EmptyState variant="unavailable" icon="search" title={S.server.nothing} body={S.server.nothingBody} level={3} />
          <Button onClick={onClear}>{S.server.reset}</Button>
        </>
      )}
    </>
  )
}

/** The notices that apply to every server page. */
export function ServerSettingsNotices({ remote, unreadable, disabled, error }: { remote: boolean; unreadable: boolean; disabled: boolean; error?: string }) {
  return (
    <>
      {error && <Callout tone="error" role="alert" title={error} />}
      {remote && <Callout tone="info" title={S.server.remote} />}
      {unreadable && <Callout tone="warn" title={S.server.runtimeUnreadable} />}
      {disabled && <Callout tone="warn" title={S.server.runtimeDisabled} />}
    </>
  )
}

export const settingLabel = (flag: string) => uiSetting(flag)?.label ?? flag
