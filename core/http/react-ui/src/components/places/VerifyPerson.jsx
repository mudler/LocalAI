/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// Verifying yourself on a bot, without leaving the picker. The words and the
// steps are those of the connection page: make a code, send it to the bot as a
// direct message, then mark the verified account as "This is me".
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, Switch } from '../ui'
import { chatConnectorsApi } from '../../utils/api'
import { when } from './words'

const POLL_MS = 3000
const MAX_PAIRED = 3

const live = (p) => !p.expires_at || new Date(p.expires_at).getTime() > Date.now()

export default function VerifyPerson({ binding, need, onChanged }) {
  const { t, i18n } = useTranslation('addons')
  const [paired, setPaired] = useState(null)
  const [code, setCode] = useState(null)
  const [done, setDone] = useState('')
  const [expired, setExpired] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const known = useRef(new Set())
  const ids = useId()
  const id = binding.id

  const read = async () => {
    const r = await chatConnectorsApi.list()
    return (r?.connectors || []).find((c) => c.id === id)?.paired || []
  }
  useEffect(() => {
    let alive = true
    read().then((list) => { if (alive) setPaired(list) }).catch(() => {})
    return () => { alive = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id])

  useEffect(() => {
    if (!code) return undefined
    const timer = setInterval(async () => {
      if (Date.now() > new Date(code.expires).getTime()) { setExpired(true); setCode(null); return }
      try {
        const list = await read()
        // A renewal keeps the sender and moves the end of the verification.
        const fresh = list.find((p) => !known.current.has(p.sender_id)
          || (paired || []).some((old) => old.sender_id === p.sender_id && old.expires_at !== p.expires_at))
        if (fresh) {
          known.current = new Set(list.map((p) => p.sender_id))
          setPaired(list); setCode(null); setDone(fresh.sender_id)
          onChanged?.()
        }
      } catch { /* the next tick tries again */ }
    }, POLL_MS)
    return () => clearInterval(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [code, id, paired, onChanged])

  const start = async () => {
    setBusy(true); setError(''); setDone(''); setExpired(false)
    try {
      // What is new is told apart from what was there just before the code.
      // Without that list nobody is waited for.
      const before = await read()
      known.current = new Set(before.map((p) => p.sender_id))
      setPaired(before)
      setCode(await chatConnectorsApi.pair(id))
    } catch (e) { setError(e?.message || '') } finally { setBusy(false) }
  }
  const setMe = async (sender, me) => {
    setBusy(true); setError('')
    try {
      // The switch shows what the host answered, never what was asked.
      setPaired((await chatConnectorsApi.setMe(id, sender, me))?.paired || [])
      onChanged?.()
    } catch (e) { setError(e?.message || '') } finally { setBusy(false) }
  }

  const people = (paired || []).filter(live)
  const full = people.length >= MAX_PAIRED
  if (!need && !code && !done) return null
  const tone = need ? 'warn' : 'ok'
  const text = need === 'none' ? t('places.verify.none', { bot: binding.name })
    : need === 'nobody' ? t('places.verify.nobody', { bot: binding.name })
    : need === 'expired' ? t('places.verify.expired', { bot: binding.name })
      : need === 'expiring' ? t('places.verify.expiring', { bot: binding.name, time: when(binding.verification.expiresAt, i18n.language) })
        : t('places.verify.ok', { bot: binding.name })

  return (
    <div className="pp-verify" data-testid="place-verify">
      <Callout tone={tone}>{text}</Callout>
      {people.length > 0 && (
        <ul className="pp-people">
          {people.map((p) => (
            <li key={p.sender_id}>
              <span className="pp-people__name" id={`${ids}-${p.sender_id}`}>{p.name ? `${p.name} · ${p.sender_id}` : p.sender_id}</span>
              <span className="pp-people__me">
                <span id={`${ids}-me-${p.sender_id}`}>{t('places.verify.me')}</span>
                <Switch checked={p.me === true} disabled={busy} labelledBy={`${ids}-me-${p.sender_id} ${ids}-${p.sender_id}`} onChange={(on) => setMe(p.sender_id, on)} testId="place-me" />
              </span>
            </li>
          ))}
        </ul>
      )}
      {people.length > 0 && <p className="pp-hint">{t('places.verify.meHelp')}</p>}
      {error && <Callout tone="error" role="alert">{error}</Callout>}
      {done && <p className="pp-hint" role="status">{t('places.verify.done', { sender: done })}</p>}
      {expired && <p className="pp-hint" role="status">{t('places.verify.codeGone')}</p>}
      {code
        ? (
          <div className="pp-code" role="status" data-testid="place-code">
            <p className="pp-code__title">{t('places.verify.codeTitle')}</p>
            <p className="pp-code__value">{code.code}</p>
            <p className="pp-hint">{t('places.verify.codeHelp', { time: when(code.expires, i18n.language) })}</p>
            <Button size="sm" variant="ghost" onClick={() => setCode(null)}>{t('places.verify.hide')}</Button>
          </div>
        )
        : need && (full
          ? <p className="pp-hint">{t('places.verify.full')}</p>
          : <div><Button size="sm" busy={busy} onClick={start} data-testid="place-verify-start">{t('places.verify.start')}</Button></div>)}
    </div>
  )
}
