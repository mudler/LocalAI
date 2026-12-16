// Every option of `local-ai run` and where it lives: a setting here, the app
// itself, or an environment variable.
import { useState } from 'react'
import { SearchField, Segmented } from '@localai/ui-kit'
import generated from '../../core/serverOptions.generated.json'
import { SERVER_SETTINGS_EXCLUDED } from '../../core/serverSettings'
import { Card } from '../parts'
import { uiSetting } from '../serverSettingsText'
import { S } from '../strings'

type Kind = 'setting' | 'app' | 'variable'

interface OptionRow {
  flag: string
  name: string
  kind: Kind
  where: string
  /** Set when the row leads to a setting. */
  goto?: string
}

/** Variables the server reads that are not options of the command. */
const ALSO_READ = ['LOCALAI_FORCE_BACKEND_SHUTDOWN', 'LOCALAI_FILE_TRANSFER_TIMEOUT', 'LOCALAI_FILE_TRANSFER_RETRIES', 'LOCALAI_DISABLE_HARDWARE_DEFAULTS', 'HF_ENDPOINT', 'HF_MIRROR']

export function coverageRows(): OptionRow[] {
  return (generated as { flag: string; env?: string[]; hidden?: boolean }[]).flatMap((o): OptionRow[] => {
    const s = uiSetting(o.flag)
    const name = o.env?.[0] ?? `--${o.flag}`
    if (s) {
      const app = !!s.managed || s.bound === 'dataFolder'
      return [{ flag: o.flag, name, kind: app ? 'app' : 'setting', where: `${S.server.categories[s.category][0]} › ${s.label}`, goto: o.flag }]
    }
    const why = S.settingExcluded[SERVER_SETTINGS_EXCLUDED[o.flag]]
    if (!why) return []
    return [{ flag: o.flag, name, kind: o.flag === 'localai-config-dir' ? 'app' : 'variable', where: why }]
  })
}

export function CoveragePage({ onGoTo }: { onGoTo: (flag: string) => void }) {
  const [filter, setFilter] = useState<'all' | Kind>('all')
  const [text, setText] = useState('')
  const rows = coverageRows()
  const count = (k: Kind) => rows.filter((r) => r.kind === k).length
  const q = text.trim().toLowerCase()
  const list = rows.filter((r) => (filter === 'all' || r.kind === filter) && (!q || `${r.name} ${r.flag} ${r.where}`.toLowerCase().includes(q)))
  return (
    <>
      <p data-testid="coverage-summary">{S.server.coverage.summary(count('setting'), rows.length, count('app'), count('variable'))}</p>
      <div className="lnr-row lnr-coverage__filter">
        <SearchField value={text} onChange={setText} label={S.server.coverage.filter} />
        <Segmented
          value={filter}
          onChange={(v) => setFilter(v as 'all' | Kind)}
          label={S.server.coverage.filter}
          options={(['all', 'setting', 'app', 'variable'] as const).map((id) => ({ id, label: S.server.coverage.kinds[id] }))}
        />
      </div>
      <Card>
        <table className="lnr-coverage">
          <thead>
            <tr>
              <th scope="col">{S.server.coverage.option}</th>
              <th scope="col">{S.server.coverage.where}</th>
            </tr>
          </thead>
          <tbody>
            {list.map((r) => (
              <tr key={r.flag}>
                <td><code>{r.name}</code></td>
                <td>
                  {r.goto ? (
                    <button type="button" className="lnr-link" onClick={() => onGoTo(r.goto!)}>{r.where}</button>
                  ) : (
                    r.where
                  )}
                </td>
              </tr>
            ))}
            {list.length === 0 && (
              <tr><td colSpan={2}>{S.server.coverage.none}</td></tr>
            )}
          </tbody>
        </table>
      </Card>
      <p className="dk-small dk-muted">
        {S.server.coverage.alsoRead} <code className="lnr-setting__names">{ALSO_READ.join(', ')}</code>
      </p>
    </>
  )
}
