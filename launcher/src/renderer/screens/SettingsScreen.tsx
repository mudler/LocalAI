import { uiSetting, type UiSetting } from '../serverSettingsText'
import { Fragment, useEffect, useId, useRef, useState } from 'react'
import { Button, Callout, Icon, Page, SearchField, StatusChip, Switch } from '@localai/ui-kit'
import type { FolderKind, LauncherSettings, LoginItemView, ServerLogLevel } from '../../shared/types'
import { hasLocal, useBridge, type NetworkView } from '../bridge'
import { Card, Field, fieldIds } from '../parts'
import { EnvVarsField } from './EnvVarsField'
import { RegistryCredentialsField } from './RegistryCredentialsField'
import { ServersTab, type ServersOpen } from './ServersTab'
import { inviteScanner } from '../invitePreview'
import { P2PKeepCard } from './P2PKeepCard'
import { UpdatesTab } from './UpdatesTab'
import { S } from '../strings'
import { SettingCategory } from '../../core/serverSettings'

import { draftErrors } from '../serverSettingsModel'
import { useServerSettings } from '../useServerSettings'
import { CoveragePage } from './CoveragePage'
import { ServerSearchResults, ServerSettingsNotices, ServerSettingsPage, type RowContext } from './ServerSettingsPage'
import { CommandSheet, ReviewSheet, serverChanges } from './ServerSettingsSheets'
import type { ShellControls, ShellData } from '../useLauncher'
import { addressOf, currentRow, draftOf, draftPatch, sandboxRow, serverVersion, timeAgo, type SettingsDraft } from '../viewModel'

export type SettingsTab = 'general' | 'servers' | 'updates' | SettingCategory | 'env' | 'all'
const APP_TABS: SettingsTab[] = ['general', 'servers', 'updates']
const SERVER_TABS: SettingsTab[] = ['access', 'signin', 'models', 'performance', 'chats', 'addons', 'knowledge', 'storage']
const ADVANCED_TABS: SettingsTab[] = ['diagnostics', 'env', 'all']
const TAB_ICONS: Record<SettingsTab, string> = {
  general: 'settings', servers: 'server', updates: 'arrow-up',
  access: 'globe', signin: 'shield', models: 'cube', performance: 'gauge', chats: 'chat', addons: 'puzzle', knowledge: 'book', storage: 'folder',
  diagnostics: 'chart-line', env: 'terminal', all: 'list',
}
const TABS: SettingsTab[] = [...APP_TABS, ...SERVER_TABS, ...ADVANCED_TABS]
/** The tabs of an app with no local server: the others set up the local server. */
const CLIENT_TABS: SettingsTab[] = APP_TABS

function tabName(t: SettingsTab): string {
  if (t === 'general' || t === 'servers' || t === 'updates') return S.settings.tabs[t]
  return S.server.categories[t][0]
}
const LOG_LEVELS: ServerLogLevel[] = ['error', 'warn', 'info', 'debug', 'trace']

export function SettingsScreen({
  data,
  controls,
  onOpenGuide,
  onConnect,
  onWorker,
  onSwitch,
  serversOpen,
  initialTab = 'general',
  now: fixedNow,
}: {
  data: ShellData
  controls: ShellControls
  onOpenGuide: () => void
  onConnect: () => void
  onWorker: () => void
  /** Makes a saved server (or `local`) the default and opens it. */
  onSwitch: (id: string) => void
  /** Open the add or edit sheet of Settings > Servers at once (from the switcher or the recovery screen). */
  serversOpen?: ServersOpen
  initialTab?: SettingsTab
  now?: number
}) {
  const b = useBridge()
  const ids = useId()
  const now = fixedNow ?? Date.now()
  const clientOnly = !data.capabilities.localServer
  const tabs = (clientOnly ? TABS.filter((t) => CLIENT_TABS.includes(t)) : TABS).filter((t) => t !== 'env' || !!b.getEnvVars)
  const [tab, setTab] = useState<SettingsTab>(tabs.includes(initialTab) ? initialTab : 'general')
  const tabRefs = useRef<(HTMLButtonElement | null)[]>([])
  const settings = data.settings
  const [edits, setEdits] = useState<Partial<SettingsDraft>>({})
  const [restartNote, setRestartNote] = useState(false)
  const [net, setNet] = useState<NetworkView>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const [loginNote, setLoginNote] = useState<string>()
  const [checking, setChecking] = useState(false)

  // The network row shows whether other devices are allowed; read again after a save, since an address can turn the key on.
  const netKey = settings?.address
  useEffect(() => {
    let live = true
    void b.getNetwork?.().then((n) => live && setNet(n)).catch(() => undefined)
    return () => {
      live = false
    }
  }, [b, netKey])

  const server = useServerSettings(data.server?.state)
  const [query, setQuery] = useState('')
  const [openGroups, setOpenGroups] = useState<Record<string, boolean>>({})
  const [showNames, setShowNames] = useState(false)
  const [sheet, setSheet] = useState<'review' | 'command'>()
  const searchRef = useRef<HTMLDivElement>(null)
  const [focusFlag, setFocusFlag] = useState<string>()

  // "/" and Ctrl+K (Cmd+K) go to the search; Escape leaves it. A dialog keeps its own keys.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const input = searchRef.current?.querySelector('input')
      if (!input || document.querySelector('[role="dialog"], [role="alertdialog"]')) return
      const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement?.tagName ?? '')
      if ((e.key === '/' && !typing) || ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k')) {
        e.preventDefault()
        input.focus()
      } else if (e.key === 'Escape' && input.value) {
        e.preventDefault()
        setQuery('')
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])

  // After a jump to a setting, its first control gets the focus.
  useEffect(() => {
    if (!focusFlag) return
    const row = document.querySelector(`[data-setting="${focusFlag}"]`)
    if (!row) return
    row.scrollIntoView?.({ block: 'center' })
    row.querySelector<HTMLElement>('input, select, textarea, button')?.focus()
    setFocusFlag(undefined)
  }, [focusFlag, tab, openGroups])

  // Without a local server there are no launcher settings to wait for.
  if (!settings && !clientOnly) return <Page className="lnr-screen" aria-busy="true" data-screen="settings" />

  const draft: SettingsDraft | undefined = settings && { ...draftOf(settings), ...edits }
  const patch = settings && draft ? draftPatch(settings, draft) : {}
  const changes = Object.keys(patch).length + Object.keys(server.pending).length
  const running = data.server?.state === 'ready' || data.server?.state === 'starting'

  // Only the local-server controls save settings; they are not shown without a local server.
  const saveNow = async (p: Partial<LauncherSettings>) => {
    if (!hasLocal(b)) return undefined
    setError(undefined)
    try {
      const r = await b.saveSettings(p)
      controls.setSettings(r.settings)
      if (r.loginItem) setLoginNote(loginItemNote(r.loginItem))
      if (r.restartRequired) setRestartNote(true)
      return r
    } catch {
      setError(S.settings.saveFailed)
      return undefined
    }
  }
  const apply = async () => {
    setSaving(true)
    setSheet(undefined)
    try {
      let restart = false
      if (Object.keys(server.pending).length > 0) {
        if (!(await server.save(server.pending))) return
        restart = true
        setRestartNote(true)
      }
      if (Object.keys(patch).length > 0) {
        const r = await saveNow(patch)
        if (!r) return
        setEdits({})
        restart ||= r.restartRequired
      }
      if (running && restart) {
        await b.restart?.()
        setRestartNote(false)
      }
    } finally {
      setSaving(false)
    }
  }
  const discard = () => {
    setEdits({})
    server.discard()
  }
  const edit = <K extends keyof SettingsDraft>(k: K, v: SettingsDraft[K]) => setEdits((e) => ({ ...e, [k]: v }))
  // The main process opens the picker, checks the folder and saves it; the renderer never sends a path.
  const pick = async (kind: FolderKind) => {
    setError(undefined)
    try {
      const r = await b.pickFolder?.(kind)
      if (!r || r.status === 'cancelled') return
      if (r.status === 'refused') {
        setError(S.settings.folderRefused[r.reason])
        return
      }
      controls.setSettings(r.settings)
      if (r.restartRequired) setRestartNote(true)
    } catch {
      setError(S.settings.saveFailed)
    }
  }
  const folder = (id: string, value: string, kind: FolderKind) => (
    <>
      <input
        className="dk-input dk-input--mono lnr-field__input"
        value={value}
        readOnly
        aria-readonly="true"
        aria-labelledby={`${id}-name`}
        aria-describedby={`${id}-note`}
        spellCheck={false}
        data-testid={`folder-${kind}`}
      />
      {b.pickFolder && <Button size="sm" onClick={() => void pick(kind)}>{S.settings.change}</Button>}
    </>
  )

  const onTabKey = (e: React.KeyboardEvent, i: number) => {
    const n = e.key === 'ArrowRight' || e.key === 'ArrowDown' ? i + 1 : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? i - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? tabs.length - 1 : null
    if (n === null) return
    e.preventDefault()
    const to = (n + tabs.length) % tabs.length
    setTab(tabs[to])
    tabRefs.current[to]?.focus()
  }

  const sb = sandboxRow(data)
  // The permissions belong to the page on show: without a local server, the current server's.
  const origin = clientOnly ? (currentRow(data)?.host ?? '') : addressOf(data.server?.endpoint ?? '')

  const sw = (id: string, checked: boolean, onChange: (v: boolean) => void) => (
    <Switch checked={checked} onChange={onChange} {...fieldIds(id)} />
  )

  const general = (
    <>
      <Card title={S.settings.window}>
        {!clientOnly && (
          <Field id={`${ids}-bar`} name={S.settings.showBar} note={S.settings.showBarNote}>
            <span className="lnr-grow" />
            {sw(`${ids}-bar`, data.statusBarSaved ?? true, async (v) => controls.setStatusBarSaved(await b.setStatusBarVisible(v)))}
          </Field>
        )}
        {b.setOpenInBrowser && data.windowSettings && (
          <Field id={`${ids}-browser`} name={S.settings.browser} note={S.settings.browserNote}>
            <span className="lnr-grow" />
            {sw(`${ids}-browser`, data.windowSettings.openInBrowser, async (v) => {
              const r = await b.setOpenInBrowser?.(v)
              if (r) controls.setWindowSettings(r)
            })}
          </Field>
        )}
        {b.setDesktopNotifications && data.windowSettings && (
          <Field
            id={`${ids}-notifications`}
            name={clientOnly ? S.settings.phoneNotifications : S.settings.notifications}
            note={clientOnly ? S.settings.phoneNotificationsNote : S.settings.notificationsNote}
          >
            <span className="lnr-grow" />
            {sw(`${ids}-notifications`, data.windowSettings.desktopNotifications, async (v) => {
              const r = await b.setDesktopNotifications?.(v)
              if (r) controls.setWindowSettings(r)
            })}
          </Field>
        )}
        {b.resetWebuiPermissions && data.windowSettings && (
          <Field name={S.settings.permissions} note={S.settings.permissionsNote(origin)}>
            <span className="lnr-grow dk-small dk-muted">{S.settings.mediaChoice(data.windowSettings.media)}</span>
            <Button
              size="sm"
              disabled={!data.windowSettings.anyRemembered}
              onClick={async () => {
                await b.resetWebuiPermissions?.()
                const r = await b.getWindowSettings?.()
                if (r) controls.setWindowSettings(r)
              }}
            >
              {S.settings.reset}
            </Button>
          </Field>
        )}
        {!clientOnly && (
          <Field name={S.settings.sandbox} note={S.settings.sandboxNote}>
            <span className="lnr-grow lnr-row lnr-row--tight">
              <StatusChip tone={sb.tone} dot>{sb.label}</StatusChip>
              <span className="dk-small dk-muted">{sb.note}</span>
            </span>
            {sb.action && <Button size="sm" onClick={onOpenGuide}>{S.settings.setUpSandbox}</Button>}
          </Field>
        )}
      </Card>

      {/* The desktop keeps its tunnels while it runs: the switch is for the client app only. */}
      {clientOnly && data.capabilities.p2p && b.getP2PKeepInBackground && <P2PKeepCard />}

      {settings && !clientOnly && (
        <Card title={S.settings.startup}>
          <Field id={`${ids}-autostart`} name={S.settings.autoStart} note={S.settings.autoStartNote}>
            <span className="lnr-grow" />
            {sw(`${ids}-autostart`, settings.autoStartServer, (v) => void saveNow({ autoStartServer: v }))}
          </Field>
          <Field id={`${ids}-login`} name={S.settings.login} note={loginNote ?? S.settings.loginNote}>
            <span className="lnr-grow" />
            {sw(`${ids}-login`, settings.startOnBoot, (v) => void saveNow({ startOnBoot: v }))}
          </Field>
        </Card>
      )}
    </>
  )

  const protection = { address: draft?.address ?? '', apiKeySet: !!net?.apiKeySet }
  const context: RowContext | undefined = server.view && {
    view: server.view,
    drafts: server.drafts,
    protection,
    showNames,
    onDraft: server.draft,
    onCommit: (flag, value) => void server.commit(flag, value),
  }

  /** The settings the launcher already had: they keep their own rows. */
  const own = (x: UiSetting): React.ReactNode | undefined => {
    if (!settings || !draft) return null
    if (x.managed === 'apiKey') {
      return (
        <Field name={x.label} note={x.help}>
          <span className="lnr-grow dk-small dk-muted">{net?.apiKeySet ? S.server.apiKeyOn : S.server.apiKeyOff}</span>
          <Button size="sm" onClick={onConnect}>{S.server.apiKeyOpen}</Button>
        </Field>
      )
    }
    if (x.managed === 'registry') {
      return (
        <Field name={x.label} note={x.help}>
          <span className="lnr-grow dk-small dk-muted">{S.server.registryBelow}</span>
        </Field>
      )
    }
    if (x.managed === 'devBackends') {
      return (
        <Field name={x.label} note={S.server.followsChannel}>
          <span className="lnr-grow" />
          <Button size="sm" onClick={() => setTab('updates')}>{S.server.openUpdates}</Button>
        </Field>
      )
    }
    switch (x.bound) {
      case 'address':
        return (
          <Field id={`${ids}-addr`} name={S.settings.address} note={S.settings.addressNote}>
            <input
              className="dk-input dk-input--mono lnr-field__input"
              value={draft.address}
              onChange={(e) => edit('address', e.target.value)}
              aria-labelledby={`${ids}-addr-name`}
              aria-describedby={`${ids}-addr-note`}
              spellCheck={false}
            />
          </Field>
        )
      case 'modelsPath':
        return (
          <Field id={`${ids}-models`} name={S.settings.models} note={S.settings.modelsNote}>
            {folder(`${ids}-models`, settings.modelsPath, 'models')}
          </Field>
        )
      case 'backendsPath':
        return (
          <Field id={`${ids}-backends`} name={S.settings.backends} note={S.settings.backendsNote}>
            {folder(`${ids}-backends`, settings.backendsPath, 'backends')}
          </Field>
        )
      case 'dataFolder':
        return (
          <Field name={x.label} note={x.help}>
            <span className="lnr-grow dk-small dk-muted">{S.server.dataFolderNote}</span>
          </Field>
        )
      case 'logLevel':
        return (
          <Field id={`${ids}-level`} name={S.settings.logLevel} note={S.settings.logLevelNote}>
            <span className="lnr-grow" />
            <span className="dk-select-wrap lnr-field__select">
              <select
                className="dk-select"
                value={draft.logLevel}
                onChange={(e) => edit('logLevel', e.target.value as ServerLogLevel)}
                aria-labelledby={`${ids}-level-name`}
                aria-describedby={`${ids}-level-note`}
              >
                {LOG_LEVELS.map((l) => (
                  <option key={l} value={l}>{l}</option>
                ))}
              </select>
            </span>
          </Field>
        )
      default:
        return undefined
    }
  }

  const pageProps = context && {
    context,
    own,
    open: openGroups,
    onToggle: (key: string) => setOpenGroups((o) => ({ ...o, [key]: !o[key] })),
  }

  const remote = !!data.servers && data.servers.defaultId !== 'local'
  const serverPage = (category: SettingCategory) =>
    pageProps && (
      <>
        <ServerSettingsNotices remote={remote} unreadable={pageProps.context.view.runtimeUnreadable} disabled={pageProps.context.view.runtimeDisabled} />
        <ServerSettingsPage
          {...pageProps}
          category={category}
          before={category === 'access' && (
            <Card title={S.settings.network}>
              <Field name={S.settings.otherDevices} note={S.settings.otherDevicesNote}>
                <span className="lnr-grow">
                  {net && (
                    <StatusChip tone={net.exposed ? (net.apiKeySet ? 'accent' : 'error') : 'idle'} dot testId="network-status">
                      {net.exposed ? (net.apiKeySet ? S.settings.otherDevicesOn : S.settings.otherDevicesOnNoKey) : S.settings.otherDevicesOff}
                    </StatusChip>
                  )}
                </span>
                <Button size="sm" onClick={onConnect}>{S.settings.openConnect}</Button>
              </Field>
            </Card>
          )}
          after={category === 'models' && <RegistryCredentialsField onRestartNeeded={() => setRestartNote(true)} />}
        />
      </>
    )

  /** Opens the section of a setting, with its group, and focuses it. */
  const goTo = (flag: string) => {
    const x = uiSetting(flag)!
    setQuery('')
    setTab(x.category)
    if (x.group) setOpenGroups((o) => ({ ...o, [`${x.category}/${x.group}`]: true }))
    setFocusFlag(flag)
  }
  const env = settings && (
    <Card>
      <EnvVarsField
        plainFileOn={settings.secretsPlaintextFile}
        onPlainFile={(on) => saveNow({ secretsPlaintextFile: on })}
        onRestartNeeded={() => setRestartNote(true)}
        onGoTo={goTo}
      />
    </Card>
  )

  const servers = data.servers ? (
    <ServersTab
      view={data.servers}
      onSwitch={onSwitch}
      open={serversOpen}
      localServer={!clientOnly}
      p2p={data.capabilities.p2p}
      onScan={inviteScanner(b, data.capabilities)}
      now={fixedNow}
    />
  ) : null
  const updates = <UpdatesTab data={data} controls={controls} now={now} />
  const runMode = !clientOnly && b.getWorker && (
        <Card>
          <Field name={S.settings.runMode} note={data.worker?.mode === 'worker' ? S.settings.runModeWorker : S.settings.runModeLocal}>
            <span className="lnr-grow" />
            <Button size="sm" onClick={onWorker}>{S.settings.changeMode}</Button>
          </Field>
        </Card>
      )

  const panel = (): React.ReactNode => {
    if (query.trim() && pageProps) {
      return <ServerSearchResults onGoTo={goTo} {...pageProps} query={query.trim()} onClear={() => setQuery('')} onAddVariable={() => { setQuery(''); setTab('env') }} />
    }
    if (tab === 'general') return general
    if (tab === 'servers') {
      return (
        <>
          {servers}
          {runMode}
        </>
      )
    }
    if (tab === 'updates') return updates
    if (tab === 'env') return env
    if (tab === 'all') return <CoveragePage onGoTo={goTo} />
    return serverPage(tab)
  }
  const errors = server.view ? draftErrors(server.view, server.drafts) : []

  const marker = (t: SettingsTab) => {
    const bad = errors.filter((x) => x.category === t).length
    if (bad) return { text: S.server.toFix(bad), node: <span className="lnr-nav__count" aria-hidden="true">{bad}</span> }
    if (Object.keys(server.pending).some((f) => uiSetting(f)!.category === t)) {
      return { text: S.server.waiting, node: <span className="lnr-nav__dot" aria-hidden="true" title={S.server.waiting} /> }
    }
    return undefined
  }
  const applyLabel = running ? S.settings.applyRestart : S.settings.save
  const reviewRows = server.view
    ? [
        ...serverChanges(server.view, server.pending, protection, (f) => server.draft(f, undefined)),
        ...Object.entries(patch).map(([k, v]) => ({
          key: k,
          label: uiSetting(k === 'address' ? 'address' : 'log-level')?.label ?? k,
          from: String(settings?.[k as keyof LauncherSettings] ?? ''),
          to: String(v),
          undo: () => setEdits((e) => { const { [k as keyof SettingsDraft]: _, ...rest } = e; return rest }),
        })),
      ]
    : []

  return (
    <Page className="lnr-screen" data-screen="settings">
      <h1 className="lnr-h">{S.settings.title}</h1>
      {data.info?.configNotice && (
        <Callout tone="warn" title={S.banner.configTitle} className="lnr-screen__banner">
          {S.banner.configBody}
        </Callout>
      )}
      <div className={clientOnly ? 'lnr-settings lnr-settings--app' : 'lnr-settings'}>
        <div className="lnr-settings__side">
          {!clientOnly && server.view && (
            <div ref={searchRef} className="lnr-settings__search">
              <SearchField value={query} onChange={setQuery} label={S.server.search} placeholder={S.server.search} />
            </div>
          )}
          <div className="lnr-nav" role="tablist" aria-orientation="vertical" aria-label={S.settings.tabsLabel}>
            {tabs.map((t, i) => (
              <Fragment key={t}>
                {!clientOnly && (t === APP_TABS[0] || t === SERVER_TABS[0] || t === ADVANCED_TABS[0]) && (
                  <span className="dk-eyebrow lnr-nav__group" role="presentation">
                    {S.server.nav[t === APP_TABS[0] ? 'app' : t === SERVER_TABS[0] ? 'localai' : 'advanced']}
                  </span>
                )}
                <button
                  ref={(el) => {
                    tabRefs.current[i] = el
                  }}
                  type="button"
                  role="tab"
                  id={`${ids}-tab-${t}`}
                  className="lnr-nav__item"
                  aria-label={tabName(t)}
                  aria-description={marker(t)?.text}
                  aria-selected={tab === t}
                  aria-controls={`${ids}-panel`}
                  tabIndex={tab === t ? 0 : -1}
                  onClick={() => {
                    setQuery('')
                    setTab(t)
                  }}
                  onKeyDown={(e) => onTabKey(e, i)}
                >
                  <Icon name={TAB_ICONS[t]} />
                  <span className="lnr-grow">{tabName(t)}</span>
                  {marker(t)?.node}
                </button>
              </Fragment>
            ))}
          </div>
        </div>
        <div id={`${ids}-panel`} role="tabpanel" aria-labelledby={`${ids}-tab-${tab}`} className="lnr-stack lnr-settings__main">
          {tab !== 'general' && tab !== 'servers' && tab !== 'updates' && !query.trim() && (
            <div className="lnr-row">
              <p className="lnr-grow dk-muted">{S.server.categories[tab][1]}</p>
              {server.view && <Button size="sm" variant="ghost" icon="terminal" onClick={() => setSheet('command')}>{S.server.commandLine}</Button>}
              {server.view && tab !== 'env' && tab !== 'all' && (
                <label className="lnr-row lnr-row--tight dk-small">
                  <Switch checked={showNames} onChange={setShowNames} label={S.server.names} />
                  <span aria-hidden="true">{S.server.names}</span>
                </label>
              )}
            </div>
          )}
          {error && <Callout tone="error" role="alert" title={error} />}
          {server.error && <Callout tone="error" role="alert" title={server.error} />}
          {server.note && <Callout tone="ok" role="status" title={server.note} />}
          {restartNote && changes === 0 && (
            <Callout
              tone="info"
              role="status"
              title={S.settings.savedRestart}
              actions={running && <Button size="sm" onClick={async () => { await b.restart?.(); setRestartNote(false) }}>{S.settings.restartNow}</Button>}
            />
          )}
          {panel()}
        </div>
      </div>
      {(changes > 0 || errors.length > 0) && (
        <div className="lnr-row lnr-actions lnr-pending" role="region" aria-label={S.settings.title}>
          {errors.length ? (
            <span className="lnr-setting__note lnr-setting__note--error">
              <button type="button" className="lnr-link" onClick={() => goTo(errors[0].flag)}>{S.server.fix(errors[0].label)}</button>
              {errors.length > 1 && ` ${S.server.andMore(errors.length - 1)}`}
            </span>
          ) : (
            <StatusChip tone="warn">{running ? S.settings.pending(changes) : S.settings.unsaved(changes)}</StatusChip>
          )}
          <span className="lnr-grow" />
          <Button onClick={discard}>{S.settings.discard}</Button>
          {server.view && <Button onClick={() => setSheet('review')}>{S.server.review}</Button>}
          <Button variant="primary" busy={saving} disabled={errors.length > 0} onClick={apply} data-testid="settings-apply">
            {applyLabel}
          </Button>
        </div>
      )}
      {sheet === 'review' && <ReviewSheet changes={reviewRows} applyLabel={applyLabel} applyDisabled={errors.length > 0 || changes === 0} onApply={() => void apply()} onClose={() => setSheet(undefined)} />}
      {sheet === 'command' && <CommandSheet drafts={server.drafts} onClose={() => setSheet(undefined)} />}
    </Page>
  )
}

/** What the Launch at login row says after a change that did not take effect; undefined after one that did. */
function loginItemNote(r: LoginItemView): string | undefined {
  if (r.status === 'ok') return undefined
  if (r.status === 'unavailable') return S.settings.loginUnavailable
  return r.reason === 'requires-approval' ? S.settings.loginApproval : S.settings.loginFailed
}
