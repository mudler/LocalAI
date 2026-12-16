import { settingsModel, parseStartLimit, GVISOR_DOCS } from './lib/model.js'

// The settings section of the Sandbox add-on, drawn on the Settings tab of the
// add-on's details for an administrator. It shows each backend with its state
// (the reason a backend does not work is collapsed under Details), the choice
// with a line for each option, and, for the host backend, the plain warning
// and the phrase that has to be typed. It is drawn with the host's settings
// kit (sdk.ui), so it looks like the host's own settings in both themes.
export function createSettings(sdk, t) {
  const { React } = sdk
  const h = React.createElement
  // eslint-disable-next-line no-unused-vars
  const { useEffect, useState, useCallback } = React
  // eslint-disable-next-line no-unused-vars
  const { Section, List, ListRow, StatusChip, Callout, Code, Choice, Field, TextInput, Button, Actions, ExternalLink } = sdk.ui

  const call = (args, options) => sdk.api.read({ arguments: args }, options)
  const fill = (key, vars) => Object.entries(vars).reduce((s, [k, v]) => s.replace(`{{${k}}}`, v), t(key))

  function BackendRow({ b, active }) {
    const inUse = b.usable && b.name === active
    return (
      <ListRow
        testId="sandbox-backend"
        title={b.name}
        status={(
          <StatusChip tone={inUse ? 'accent' : b.usable ? 'ok' : 'idle'} testId="sandbox-backend-state">
            {inUse ? t('sandbox.settings.inUse') : b.usable ? t('sandbox.settings.usable') : t('sandbox.settings.unavailable')}
          </StatusChip>
        )}
        meta={t(`sandbox.settings.about.${['kvm', 'gvisor', 'vz', 'host'].includes(b.name) ? b.name : 'other'}`)}
        details={!b.usable && b.reason ? <Code testId="sandbox-backend-reason">{b.reason}</Code> : null}
        detailsLabel={t('sandbox.settings.details')}
      >
        {b.namespaceHint && (
          <p className="sandbox-settings__hint" data-testid="sandbox-gvisor-hint">
            {t('sandbox.settings.gvisorHint')}{' '}
            <ExternalLink href={GVISOR_DOCS} testId="sandbox-gvisor-docs">{t('sandbox.settings.gvisorDocs')}</ExternalLink>
          </p>
        )}
      </ListRow>
    )
  }

  function SandboxSettingsView({ model, draft, phrase, limit = '', busy, error, limitError = '', shareError = '', onDraft, onPhrase, onSave, onLimit, onSaveLimit, onShare }) {
    if (model.hidden) return null
    const usable = new Map(model.backends.map(b => [b.name, b.usable]))
    const options = model.options.map(o => ({
      value: o.value,
      label: t(`sandbox.settings.option.${o.value}`),
      description: t(`sandbox.settings.explain.${o.value}`),
      chip: o.value === model.setting
        ? <StatusChip tone="accent">{t('sandbox.settings.saved')}</StatusChip>
        : usable.get(o.value) === false ? <StatusChip tone="idle">{t('sandbox.settings.unavailable')}</StatusChip> : null,
    }))
    return (
      <div className="sandbox-settings" data-testid="sandbox-settings">
        {model.hostNotice && (
          <Callout tone="warn" role="alert" testId="sandbox-host-notice">{t('sandbox.settings.hostNotice')}</Callout>
        )}
        <Section
          title={t('sandbox.settings.backendsTitle')}
          description={model.canRun ? fill('sandbox.settings.runsOn', { backend: model.active }) : t('sandbox.settings.cannotRun')}
          testId="sandbox-backends"
        >
          <List label={t('sandbox.settings.backendsTitle')}>
            {model.backends.map(b => <BackendRow key={b.name} b={b} active={model.active} />)}
          </List>
        </Section>
        <Section title={t('sandbox.settings.choice')} description={t('sandbox.settings.choiceIntro')}>
          <Choice legend={t('sandbox.settings.choice')} hideLegend value={draft} onChange={onDraft} options={options} disabled={busy} testId="sandbox-choice" />
          {draft === 'host' && (
            <Callout tone="warn" title={t('sandbox.settings.hostTitle')} testId="sandbox-host-warning">
              {t('sandbox.settings.hostWarning')}
            </Callout>
          )}
          {draft === 'host' && model.needsHostConfirmation && (
            <Field label={t('sandbox.settings.hostPhraseLabel')} help={t('sandbox.settings.hostPhrase')}>
              <TextInput value={phrase} onChange={onPhrase} disabled={busy} testId="sandbox-host-phrase" />
            </Field>
          )}
          {error && <Callout tone="error" role="alert" testId="sandbox-error">{error}</Callout>}
          <Actions>
            <Button variant="primary" size="sm" busy={busy} disabled={busy || draft === model.setting} onClick={onSave} testId="sandbox-save">{t('sandbox.settings.save')}</Button>
          </Actions>
        </Section>
        {model.sharedBase && (
          <Section title={t('sandbox.settings.shareTitle')} description={t('sandbox.settings.shareIntro')} testId="sandbox-share">
            <StatusChip tone={model.sharedBase.enabled ? 'accent' : 'idle'} testId="sandbox-share-state">
              {model.sharedBase.enabled ? t('sandbox.settings.shareOn') : t('sandbox.settings.shareOff')}
            </StatusChip>
            {model.sharedBase.shared + model.sharedBase.copied > 0 && (
              <p className="sandbox-settings__hint" data-testid="sandbox-share-counts">{fill('sandbox.settings.shareCounts', model.sharedBase)}</p>
            )}
            {model.sharedBase.enabled && model.sharedBase.fallback && (
              <Callout tone="warn" title={t('sandbox.settings.shareFallback')} testId="sandbox-share-fallback">
                <Code>{model.sharedBase.fallback}</Code>
              </Callout>
            )}
            {shareError && <Callout tone="error" role="alert" testId="sandbox-share-error">{shareError}</Callout>}
            <Actions>
              <Button variant="primary" size="sm" busy={busy} disabled={busy} onClick={onShare} testId="sandbox-share-toggle">
                {model.sharedBase.enabled ? t('sandbox.settings.shareDisable') : t('sandbox.settings.shareEnable')}
              </Button>
            </Actions>
          </Section>
        )}
        {model.startLimit && (
          <Section title={t('sandbox.settings.startTitle')} description={t('sandbox.settings.startIntro')}>
            <Field label={t('sandbox.settings.startLabel')} help={fill('sandbox.settings.startHelp', model.startLimit)}>
              <TextInput value={limit} onChange={onLimit} disabled={busy} testId="sandbox-start-limit" />
            </Field>
            {limitError && <Callout tone="error" role="alert" testId="sandbox-start-limit-error">{limitError}</Callout>}
            <Actions>
              <Button variant="primary" size="sm" busy={busy} disabled={busy || parseStartLimit(limit, model.startLimit) === null || parseStartLimit(limit, model.startLimit) === model.startLimit.minutes} onClick={onSaveLimit} testId="sandbox-start-limit-save">{t('sandbox.settings.save')}</Button>
            </Actions>
          </Section>
        )}
      </div>
    )
  }

  function SandboxSettings() {
    const [model, setModel] = useState(null)
    const [draft, setDraft] = useState('auto')
    const [phrase, setPhrase] = useState('')
    const [busy, setBusy] = useState(false)
    const [error, setError] = useState('')
    const [limit, setLimit] = useState('')
    const [limitError, setLimitError] = useState('')
    const [shareError, setShareError] = useState('')
    const refresh = useCallback(async () => {
      try {
        const m = settingsModel(await call({ tool: 'status' }))
        setModel(m)
        if (!m.hidden) setDraft(m.setting)
        if (m.startLimit) setLimit(String(m.startLimit.minutes))
      } catch {
        setModel({ hidden: true })
      }
    }, [])
    useEffect(() => { refresh() }, [refresh])
    if (model === null) return <p className="sandbox-settings__loading" aria-busy="true" data-testid="sandbox-loading">{t('sandbox.settings.loading')}</p>
    const save = async () => {
      setBusy(true)
      setError('')
      try {
        if (draft === 'host' && model.needsHostConfirmation) {
          const ok = await call({ tool: 'confirm-host', phrase })
          if (ok?.ok !== true) throw new Error(ok?.error || t('sandbox.settings.failed'))
        }
        const done = await call({ tool: 'set-backend', backend: draft })
        if (done?.ok !== true) throw new Error(done?.error || t('sandbox.settings.failed'))
        setPhrase('')
        await refresh()
      } catch (e) {
        setError(e?.message || t('sandbox.settings.failed'))
      } finally {
        setBusy(false)
      }
    }
    const saveLimit = async () => {
      const minutes = parseStartLimit(limit, model.startLimit)
      if (minutes === null) return
      setBusy(true)
      setLimitError('')
      try {
        const done = await call({ tool: 'set-start-limit', minutes })
        if (done?.ok !== true) throw new Error(done?.error || t('sandbox.settings.failed'))
        await refresh()
      } catch (e) {
        setLimitError(e?.message || t('sandbox.settings.failed'))
      } finally {
        setBusy(false)
      }
    }
    const toggleShare = async () => {
      setBusy(true)
      setShareError('')
      try {
        const done = await call({ tool: 'set-shared-base', enabled: !model.sharedBase.enabled })
        if (done?.ok !== true) throw new Error(done?.error || t('sandbox.settings.failed'))
        await refresh()
      } catch (e) {
        setShareError(e?.message || t('sandbox.settings.failed'))
      } finally {
        setBusy(false)
      }
    }
    return <SandboxSettingsView model={model} draft={draft} phrase={phrase} limit={limit} busy={busy} error={error} limitError={limitError} shareError={shareError} onDraft={setDraft} onPhrase={setPhrase} onSave={save} onLimit={setLimit} onSaveLimit={saveLimit} onShare={toggleShare} />
  }

  return { SandboxSettings, SandboxSettingsView }
}
