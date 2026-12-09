/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../ui'
import { chatConnectorsApi } from '../../../utils/api'
import { notifyAddress, notifyLabel, notifyOptions } from '../../../addons/notifyChat'

// The way out of "has no chat for notifications": the chats the host already
// knows for the connection, and a button that sets the chosen one. It writes
// through the connection's own route with the person's session, so the
// add-on has no part in it. The setup is read again after a save.
export default function NotifyChoice({ binding, disabled, onDone }) {
  const { t } = useTranslation('addons')
  const [state, setState] = useState({ status: 'loading', choices: [] })
  const [chat, setChat] = useState('')
  const [result, setResult] = useState(null)
  const [busy, setBusy] = useState(false)
  const [href, setHref] = useState('/app/chats/connectors')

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
        setChat(choices[0]?.chat || '')
      },
      () => { if (live) setState({ status: 'error', choices: [] }) },
    )
    return () => { live = false }
  }, [id, kind])

  const use = async () => {
    setBusy(true); setResult(null)
    try {
      await chatConnectorsApi.setNotify(binding.id, chat)
      setResult({ ok: true, chat })
      onDone?.()
    } catch (e) {
      setResult({ ok: false, message: e?.message || '' })
    } finally {
      setBusy(false)
    }
  }

  const open = <Button size="sm" variant="ghost" to={href} data-testid="notify-open">{t('setup.notify.open')}</Button>
  if (state.status === 'loading') return <span className="ao-note" role="status">{t('setup.notify.loading')}</span>
  if (state.status === 'error' || state.choices.length === 0) {
    return (
      <span className="ao-notify" data-testid="notify-none">
        <span className="ao-note">{t(state.status === 'error' ? 'setup.notify.loadFailed' : 'setup.notify.none')}</span>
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
            {state.choices.map(c => (
              <option key={c.chat} value={c.chat}>{notifyLabel(c)}{c.source ? ` · ${t(`setup.notify.source.${c.source}`, { defaultValue: c.source })}` : ''}</option>
            ))}
          </select>
        </span>
      </label>
      <Button size="sm" variant="primary" disabled={!chat || busy || disabled} onClick={use} data-testid="notify-use">{t('setup.notify.use')}</Button>
      {open}
      {result && (
        <span className={result.ok ? 'ao-note' : 'ao-note ao-warn-text'} role="status" data-testid="notify-result">
          {result.ok ? t('setup.notify.done', { chat: result.chat }) : t('setup.notify.failed', { message: result.message })}
        </span>
      )}
    </span>
  )
}
