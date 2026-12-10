import { useEffect, useMemo, useState } from 'react'
import { createHostSettingsClient } from '../../utils/hostSettingsClient'
import { createAddonsApi } from '../../utils/addonsApi'
import { chatConnectorsApi } from '../../utils/api'
import { apiUrl } from '../../utils/basePath'
import { bytesToMib, formatFileSize, mibToBytes } from '../../utils/fileSize'
import { useHostSettings } from '../../hooks/useHostSettings'

const MIN_BYTES = 1024 // mirrors hostsettings.MinFilesCeiling
const MAX_BYTES = 2 ** 40

// The host ceiling of the files that connector add-ons move: the owner policy
// key connector_files_ceiling_bytes. No bot can go above it. The numbers in
// effect come from the server, so the page names no limit of its own.
export default function ConnectorFilesSettings() {
  const client = useMemo(() => createHostSettingsClient({ api: createAddonsApi({ base: apiUrl }) }), [])
  const owner = useHostSettings(client, 'connector-files')
  const [files, setFiles] = useState(null)
  const [text, setText] = useState('')
  const saved = owner.snapshot?.policy.connector_files_ceiling_bytes

  useEffect(() => {
    chatConnectorsApi.kinds().then((r) => setFiles(r.kinds?.[0]?.files || null)).catch(() => {})
  }, [saved])
  useEffect(() => { if (saved !== undefined) setText(bytesToMib(saved)) }, [saved])

  const bytes = mibToBytes(text)
  const bad = text.trim() !== '' && (bytes < MIN_BYTES || bytes > MAX_BYTES)
  const disabled = !owner.snapshot || owner.busy || !!owner.error
  return <section aria-label="Connector files" data-testid="owner-connector-files" className="st-owner">
    <div className="st-row" data-field="connector_files_ceiling_bytes">
      <div className="st-row__main">
        <div className="st-row__title">
          <label htmlFor="st-connector-files-ceiling" className="st-row__label">Largest file a connector may move, in MiB</label>
        </div>
        <p className="st-row__desc">No bot can send or read a larger file, whatever its add-on or its owner setting says. Leave it empty for the default.
          {files?.host_ceiling_bytes > 0 && <> Now: {formatFileSize(files.host_ceiling_bytes)}.</>}</p>
        {bad && <p className="st-note" role="alert">Use a size from {formatFileSize(MIN_BYTES)} to {formatFileSize(MAX_BYTES)}, or leave it empty.</p>}
      </div>
      <div className="st-row__control" data-kind="int">
        <input id="st-connector-files-ceiling" className="dk-input st-num" type="number" min="0" step="any" inputMode="decimal" value={text}
          data-testid="connector-files-ceiling" placeholder="Default" disabled={disabled} onChange={e => setText(e.target.value)} />
      </div>
    </div>
    {owner.error && <div role="alert" className="st-owner__error">Owner settings unavailable or changed: {owner.error.message}
      <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm" disabled={owner.busy} onClick={owner.reload}>Reload and rebase edits</button>
      {owner.uncertain && <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm" disabled={owner.busy} onClick={() => owner.save({})}>Retry same operation</button>}
    </div>}
    <div className="st-owner__foot">
      <button type="button" className="dk-btn dk-btn--primary dk-btn--sm" disabled={disabled || bad || bytes === saved}
        onClick={() => owner.save({ connector_files_ceiling_bytes: bytes })}>Apply file ceiling</button>
    </div>
  </section>
}
