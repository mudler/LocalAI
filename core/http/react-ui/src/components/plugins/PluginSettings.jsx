/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import { Button, Callout, LoadError, SkeletonRows, Tag } from '../ui'
import { configForm, configPayload, errorKey, secretsPayload, seenAddresses, settingsBlockers } from './pluginState'

// How long after the last keystroke the addresses are asked again.
const PREVIEW_AFTER = 300

// The settings of a plugin for the person (its userConfig). A sensitive
// setting is write only: the server says that it is set and never sends it.
// Under the fields are the addresses the plugin connects to with these
// values; Save sends them back, so nothing is saved for an address the person
// has not seen. They apply on Save.
export default function PluginSettings({ install, api, onClose, onSaved }) {
  const { t } = useTranslation('addons')
  const [state, setState] = useState({ status: 'loading', options: [], error: null })
  const [me, setMe] = useState(null)
  const [form, setForm] = useState({})
  const [secrets, setSecrets] = useState({})
  const [cleared, setCleared] = useState({})
  const [preview, setPreview] = useState({ stale: false, servers: [], error: null })
  const [round, setRound] = useState(0)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState(null)
  const [saved, setSaved] = useState(false)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const ctl = new AbortController()
    setState({ status: 'loading', options: [], error: null })
    Promise.all([api.detail(install.id, ctl.signal), api.me(install.id, ctl.signal)])
      .then(([d, mine]) => {
        const options = d?.model?.userConfig || []
        setState({ status: 'ready', options, error: null })
        setMe(mine)
        setForm(configForm(options, mine?.config))
        setPreview({ stale: options.length > 0, servers: mine?.servers || [], error: null })
      })
      .catch((e) => { if (!ctl.signal.aborted) setState({ status: 'error', options: [], error: e }) })
    return () => ctl.abort()
  }, [install.id, attempt]) // eslint-disable-line react-hooks/exhaustive-deps

  // The server expands the addresses: what the person sees is what it uses.
  // Only the plain values are sent.
  const config = JSON.stringify(configPayload(state.options, form))
  useEffect(() => {
    if (state.status !== 'ready' || state.options.length === 0) return undefined
    let current = true
    setPreview((p) => ({ ...p, stale: true }))
    const timer = setTimeout(() => {
      api.setMe(install.id, { config: JSON.parse(config), dryRun: true })
        .then((out) => { if (current) setPreview({ stale: false, servers: out?.servers || [], error: null }) })
        .catch((e) => { if (current) setPreview({ stale: true, servers: [], error: e }) })
    }, PREVIEW_AFTER)
    return () => { current = false; clearTimeout(timer) }
  }, [config, state.status, round]) // eslint-disable-line react-hooks/exhaustive-deps

  const set = (key, value) => { setSaved(false); setError(null); setForm((f) => ({ ...f, [key]: value })) }
  const setSecret = (key, value) => { setSaved(false); setError(null); setSecrets((s) => ({ ...s, [key]: value })) }
  const isSet = (key) => (me?.secretsSet || []).includes(key) && !cleared[key]
  const clear = (key) => { setSaved(false); setCleared((c) => ({ ...c, [key]: true })); setSecrets((s) => ({ ...s, [key]: '' })) }
  const { missing, reenter } = settingsBlockers(state.options, form, secrets, me?.secretsSet, cleared, preview.servers)
  const blocked = preview.stale || missing.length > 0 || reenter.length > 0

  const save = async (e) => {
    e?.preventDefault?.()
    if (blocked) return
    setSaving(true)
    setError(null)
    try {
      const out = await api.setMe(install.id, {
        config: configPayload(state.options, form),
        secrets: secretsPayload(state.options, secrets, cleared),
        addresses: seenAddresses(preview.servers),
      })
      setMe(out)
      setSecrets({})
      setCleared({})
      setPreview({ stale: false, servers: out?.servers || [], error: null })
      setSaved(true)
      onSaved?.()
    } catch (err) {
      setError(err)
      // The addresses changed under the form: show the current ones.
      if (err?.type === 'confirm_address' || err?.type === 'secret_again') setRound((n) => n + 1)
    } finally {
      setSaving(false)
    }
  }
  const say = (e) => (errorKey(e) ? t(errorKey(e), { defaultValue: e.message }) : e.message)
  const titleOf = (key) => state.options.find((o) => o.key === key)?.title || key

  return (
    <SideSheet
      title={t('plugins.settings.title', { name: install.name || install.plugin })}
      description={t('plugins.settings.description')}
      onClose={onClose}
      pending={saving}
      closeLabel={t('plugins.review.cancel')}
      testId="plugin-settings"
      labelId="plugin-settings-title"
      footer={(
        <>
          <Button variant="ghost" onClick={onClose} disabled={saving}>{t('plugins.review.cancel')}</Button>
          <Button variant="primary" icon="save" busy={saving} disabled={saving || state.status !== 'ready' || state.options.length === 0 || blocked} onClick={save} data-testid="plugin-settings-save">{t('plugins.settings.save')}</Button>
        </>
      )}
    >
      {state.status === 'loading' && <SkeletonRows count={3} />}
      {state.status === 'error' && <LoadError title={t('plugins.settings.loadFailed')} error={state.error} onRetry={() => setAttempt((n) => n + 1)} />}
      {state.status === 'ready' && (
        <form className="pl-form" onSubmit={save} noValidate>
          {state.options.length === 0 && <p className="pl-quiet">{t('plugins.settings.none')}</p>}
          {me?.needsSetup && !saved && (
            <Callout tone="warn" icon="sliders" testId="plugin-settings-needs-setup">{t('plugins.settings.needsSetup')}</Callout>
          )}
          {state.options.map((o) => {
            const id = `pl-opt-${o.key}`
            const label = (
              <span className="pl-field__label">
                {o.title || o.key}{o.required && <span className="pl-quiet"> {t('plugins.settings.required')}</span>}
              </span>
            )
            if (o.type === 'boolean' && !o.sensitive) {
              return (
                <label key={o.key} className="pl-check" htmlFor={id}>
                  <input id={id} type="checkbox" className="dk-check" checked={Boolean(form[o.key])} onChange={(e) => set(o.key, e.target.checked)} />
                  <span>{label}{o.description && <span className="pl-field__help">{o.description}</span>}</span>
                </label>
              )
            }
            let control
            if (o.sensitive) {
              control = (
                <input id={id} className="dk-input" type="password" autoComplete="new-password" spellCheck={false}
                  placeholder={isSet(o.key) ? t('plugins.settings.secretKept') : ''}
                  value={secrets[o.key] ?? ''} onChange={(e) => setSecret(o.key, e.target.value)} data-testid={`plugin-settings-secret-${o.key}`} />
              )
            } else if (Array.isArray(o.options) && o.options.length > 0) {
              control = (
                <span className="dk-select-wrap">
                  <select id={id} className="dk-select" value={form[o.key] ?? ''} onChange={(e) => set(o.key, e.target.value)}>
                    {!o.required && <option value="">{t('plugins.settings.unset')}</option>}
                    {o.options.map((v) => <option key={v} value={v}>{v}</option>)}
                  </select>
                </span>
              )
            } else {
              control = (
                <input id={id} className="dk-input" type={o.type === 'number' ? 'number' : 'text'} min={o.min ?? undefined} max={o.max ?? undefined}
                  value={form[o.key] ?? ''} onChange={(e) => set(o.key, e.target.value)} data-testid="plugin-settings-field" />
              )
            }
            return (
              <div key={o.key} className="pl-field">
                <label htmlFor={id}>{label}</label>
                {control}
                {o.description && <span className="pl-field__help">{o.description}</span>}
                {o.sensitive && isSet(o.key) && (
                  <span className="pl-field__row">
                    <Tag icon="lock">{t('plugins.settings.secretSet')}</Tag>
                    <Button variant="ghost" size="sm" onClick={() => clear(o.key)} data-testid={`plugin-settings-clear-${o.key}`}>{t('plugins.settings.secretClear')}</Button>
                  </span>
                )}
                {reenter.includes(o.key) && (
                  <span className="pl-field__warn" role="alert" data-testid={`plugin-settings-reenter-${o.key}`}>{t('plugins.settings.reenter')}</span>
                )}
              </div>
            )
          })}
          {preview.servers.length > 0 && (
            <section className="pl-section" aria-labelledby="pl-addresses" data-testid="plugin-settings-addresses">
              <h3 className="pl-section__title" id="pl-addresses">{t('plugins.settings.addresses')}</h3>
              {preview.servers.map((s) => (
                <div key={s.name} className="pl-field" data-testid="plugin-settings-address" data-state={s.state}>
                  <span className="pl-field__label">{s.name}</span>
                  <code className="pl-mono pl-address">{s.address}</code>
                  {(s.secrets || []).length > 0 && s.state !== 'refused' && (
                    <span className="pl-field__help">{t('plugins.settings.sends', { names: s.secrets.map(titleOf).join(', ') })}</span>
                  )}
                  {s.state === 'refused' && <span className="pl-field__warn">{s.reason}</span>}
                </div>
              ))}
            </section>
          )}
          {preview.error && <Callout tone="error" role="alert">{say(preview.error)}</Callout>}
          {error && <Callout tone="error" role="alert" testId="plugin-settings-error">{say(error)}</Callout>}
          {saved && <Callout tone="ok" role="status" testId="plugin-settings-saved">{t('plugins.settings.saved')}</Callout>}
        </form>
      )}
    </SideSheet>
  )
}
