/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../ui'
import { chatConnectorsApi } from '../../../utils/api'
import { defaultChat, notifyAddress, notifyLabel, notifyOptions } from '../../../addons/notifyChat'

// The way out of "has no chat for notifications": the chats the host already
// knows for the connection, and a button that sets the chosen one. It writes
// through the connection's own route with the person's session, so the
// add-on has no part in it. The setup is read again after a save.
// How long the saved line stays before the setup is read again and the notice goes.
const SHOWN_MS = 1800

// warning is the sentence about who reads what the add-on sends to a chat, for
// a connection it sends to by default.
export default function NotifyChoice({ binding, disabled, onDone, warning, shownMs = SHOWN_MS }) {
  const { t } = useTranslation('addons')
  const [state, setState] = useState({ status: 'loading', choices: [] })
  const [chat, setChat] = useState('')
  const [result, setResult] = useState(null)
  const [busy, setBusy] = useState(false)
  const [href, setHref] = useState('/app/chats/connectors')
  const [attempt, setAttempt] = useState(0)
  // The read after a save runs when the line was shown, or at once if the notice goes first.
  const pending = useRef(null)
  useEffect(() => () => { if (pending.current) { clearTimeout(pending.current.timer); pending.current.run() } }, [])

  const { id, kind } = binding
  useEffect(() => {
    let live = true
    // The address of the connection's own page; the list of connections when the kinds cannot be read.
    chatConnectorsApi.kinds().then((r) => { if (live) setHref(notifyAddress(r?.kinds || r, { id, kind })) }, () => {})
    chatConnectorsApi.notify(id).then(
      (r) => {
        if (!live) return
        const choices = notifyOptions(r?.choices)
        setState({ status: 'ready', choices })
        setChat(defaultChat(choices))
      },
      () => { if (live) setState({ status: 'error', choices: [] }) },
    )
    return () => { live = false }
  }, [id, kind, attempt])

  const use = async () => {
    setBusy(true); setResult(null)
    try {
      await chatConnectorsApi.setNotify(binding.id, chat)
      setResult({ ok: true, chat })
      let ran = false
      const run = () => { if (!ran) { ran = true; pending.current = null; onDone?.() } }
      pending.current = { run, timer: setTimeout(run, shownMs) }
    } catch {
      // The server's words are English: say it generally, the setting stays on the connection.
      setResult({ ok: false })
    } finally {
      setBusy(false)
    }
  }

  // A page that leaves this one drops the unsaved choices of the setup.
  const open = <Button size="sm" variant="ghost" to={disabled ? undefined : href} disabled={disabled} title={disabled ? t('setup.saveFirst') : undefined} data-testid="notify-open">{t('setup.notify.open')}</Button>
  if (state.status === 'loading') return <span className="ao-note" role="status">{t('setup.notify.loading')}</span>
  if (state.status === 'error' || state.choices.length === 0) {
    return (
      <span className="ao-notify" data-testid="notify-none">
        <span className="ao-note">{t(state.status === 'error' ? 'setup.notify.loadFailed' : 'setup.notify.none')}</span>
        <Button size="sm" variant="ghost" onClick={() => { setState({ status: 'loading', choices: [] }); setAttempt(n => n + 1) }} data-testid="notify-again">{t('setup.notify.again')}</Button>
        {open}
      </span>
    )
  }
  return (
    <span className="ao-notify" data-testid="notify-choice">
      <label className="ao-notify__pick">
        <span className="ao-note">{t('setup.notify.pick')}</span>
        <span className="dk-select-wrap">
          <select className="dk-select" value={chat} disabled={busy || disabled} onChange={(e) => setChat(e.target.value)} data-testid="notify-select">
            {!chat && <option value="">{t('setup.notify.choose')}</option>}
            {state.choices.map(c => (
              <option key={c.chat} value={c.chat}>{notifyLabel(c)}{c.source ? ` · ${t(`setup.notify.source.${c.source}`, { defaultValue: c.source })}` : ''}</option>
            ))}
          </select>
        </span>
      </label>
      <Button size="sm" variant="primary" disabled={!chat || busy || disabled || Boolean(result?.ok)} onClick={use} data-testid="notify-use">{t('setup.notify.use')}</Button>
      {open}
      {chat && !result?.ok && (
        <span className="ao-notify__about">
          {warning && <span className="ao-note ao-warn-text" data-testid="notify-destination">{warning(notifyLabel(state.choices.find(c => c.chat === chat)))}</span>}
          <span className="ao-note" data-testid="notify-also">{t('setup.notify.alsoGets')}</span>
        </span>
      )}
      {result && (
        <span className={result.ok ? 'ao-note' : 'ao-note ao-warn-text'} role="status" data-testid="notify-result">
          {result.ok ? t('setup.notify.done', { chat: result.chat }) : t('setup.notify.failed', { message: result.message })}
        </span>
      )}
    </span>
  )
}
