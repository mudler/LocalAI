/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState, useEffect } from 'react'
import { Link, useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../context/AuthContext'
import { myP2PApi, profileApi, usageApi, promptCacheApi } from '../utils/api'
import { totalsOf, groupUsage, compactCount } from '../utils/traffic'
import { timeUntil, initialOf } from '../utils/access'
import { Button, Callout, EmptyState, LoadError, Page, PageHeader, SkeletonRows, Tabs, useLoad } from '../components/ui'
import ConfirmDialog from '../components/ConfirmDialog'
import ApiKeysPanel from '../components/users/ApiKeysPanel'
import { AboutYouTab, AppearanceTab, NavigationTab, SlotsTab, StringsTab } from '../components/wellknown/SettingsTabs'
import DefaultsTab from '../components/wellknown/DefaultsTab'
import SoundTab from '../components/wellknown/SoundTab'
import MemoryTab from '../components/MemoryTab'
import MemorySettings from '../components/MemorySettings'
import MyDevicesPanel from '../components/p2p/MyDevicesPanel'
import './access.css'

const TABS = [
  { id: 'profile', labelKey: 'account.tabs.profile' },
  { id: 'security', labelKey: 'account.tabs.security' },
  { id: 'keys', labelKey: 'account.tabs.apiKeys' },
  { id: 'usage', labelKey: 'account.tabs.usage' },
  // Shown only to a user with p2p_pair while the server shares over P2P.
  { id: 'devices', labelKey: 'account.tabs.devices', pairing: true },
  { id: 'cache', labelKey: 'account.tabs.promptCache' },
  { id: 'about', labelKey: 'account.tabs.about', files: true },
  { id: 'memory', labelKey: 'account.tabs.memory', files: true },
  { id: 'appearance', labelKey: 'account.tabs.appearance', files: true, browser: true },
  { id: 'defaults', labelKey: 'account.tabs.defaults', files: true },
  { id: 'navigation', labelKey: 'account.tabs.navigation', files: true },
  { id: 'slots', labelKey: 'account.tabs.slots', files: true },
  { id: 'strings', labelKey: 'account.tabs.strings', files: true },
  { id: 'sound', labelKey: 'account.tabs.sound', files: true },
]

// Wide tabs hold two cards side by side, or a form and its preview.
const WIDE_TABS = new Set(['about', 'appearance', 'defaults', 'navigation', 'slots', 'strings', 'sound'])

const WINDOW_WORDS = { '1m': 'minute', '5m': '5 minutes', '1h': 'hour', '6h': '6 hours', '1d': 'day', '7d': 'week', '30d': '30 days' }

function ProfileTab({ addToast }) {
  const { t } = useTranslation('auth')
  const { user, refresh } = useAuth()
  const [name, setName] = useState(user?.name || '')
  const [avatarUrl, setAvatarUrl] = useState(user?.avatarUrl || '')
  const [saving, setSaving] = useState(false)
  const [avatarOk, setAvatarOk] = useState(true)

  useEffect(() => { if (user?.name) setName(user.name) }, [user?.name])
  useEffect(() => { setAvatarUrl(user?.avatarUrl || '') }, [user?.avatarUrl])
  useEffect(() => { setAvatarOk(true) }, [avatarUrl])

  const hasChanges = (name.trim() && name.trim() !== user?.name) || (avatarUrl.trim() !== (user?.avatarUrl || ''))

  const handleSave = async (e) => {
    e.preventDefault()
    if (!name.trim() || !hasChanges) return
    setSaving(true)
    try {
      await profileApi.updateProfile(name.trim(), avatarUrl.trim())
      addToast(t('account.profile.updated'), 'success')
      refresh()
    } catch (err) {
      addToast(t('account.profile.updateFailed', { message: err.message }), 'error')
    } finally {
      setSaving(false)
    }
  }

  const shown = avatarUrl.trim() || user?.avatarUrl
  return (
    <form className="ac-form" onSubmit={handleSave} data-testid="account-profile">
      <div className="dk-field">
        <label className="dk-label" htmlFor="ac-name">{t('account.profile.displayName')}</label>
        <input id="ac-name" type="text" className="dk-input" value={name} maxLength={100} disabled={saving} onChange={(e) => setName(e.target.value)} aria-describedby="ac-name-hint" />
        <p className="dk-hint" id="ac-name-hint">{t('account.profile.displayNameDescription')}</p>
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor="ac-avatar">{t('account.profile.avatarUrl')}</label>
        <input id="ac-avatar" type="url" className="dk-input" value={avatarUrl} maxLength={512} disabled={saving} placeholder={t('account.profile.avatarUrlPlaceholder')} onChange={(e) => setAvatarUrl(e.target.value)} aria-describedby="ac-avatar-hint" />
        <p className="dk-hint" id="ac-avatar-hint">{t('account.profile.avatarUrlDescription')}</p>
      </div>
      <div className="ac-who">
        <span className="us-avatar us-avatar--lg">
          {shown && avatarOk
            ? <img src={shown} alt="" onError={() => setAvatarOk(false)} />
            : <span aria-hidden="true">{initialOf(user || {})}</span>}
        </span>
        <span className="ac-who__text">
          <strong>{user?.email}</strong>
          <span>{user?.role} · {user?.provider || 'local'} {t('account.profile.signIn')}</span>
        </span>
      </div>
      <div className="ac-actions">
        <Button type="submit" variant="primary" busy={saving} disabled={!name.trim() || !hasChanges}>
          {saving ? t('account.profile.saving') : t('account.profile.save')}
        </Button>
      </div>
    </form>
  )
}

function SecurityTab({ addToast }) {
  const { t } = useTranslation('auth')
  const { user } = useAuth()
  const isLocal = user?.provider === 'local'
  const [currentPw, setCurrentPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [saving, setSaving] = useState(false)
  const [weakWarning, setWeakWarning] = useState('')
  const [acknowledgeWeak, setAcknowledgeWeak] = useState(false)

  if (!isLocal) {
    return (
      <Callout icon="shield" testId="account-oauth-only" className="ac-callout">
        {t('account.security.oauthOnly', { provider: user?.provider || 'OAuth' })}
      </Callout>
    )
  }

  const handleSubmit = async (e) => {
    e.preventDefault()
    if (newPw !== confirmPw) {
      addToast(t('account.security.passwordsDoNotMatch'), 'error')
      return
    }
    setSaving(true)
    try {
      await profileApi.changePassword(currentPw, newPw, acknowledgeWeak)
      addToast(t('account.security.changed'), 'success')
      setCurrentPw(''); setNewPw(''); setConfirmPw(''); setWeakWarning(''); setAcknowledgeWeak(false)
    } catch (err) {
      if (err.body?.overridable) setWeakWarning(err.body.error || err.message)
      else addToast(err.message, 'error')
    } finally {
      setSaving(false)
    }
  }

  return (
    <form className="ac-form" onSubmit={handleSubmit} data-testid="account-security">
      <div className="dk-field">
        <label className="dk-label" htmlFor="ac-cur">{t('account.security.currentPassword')}</label>
        <input id="ac-cur" type="password" className="dk-input" value={currentPw} autoComplete="current-password" required disabled={saving} placeholder={t('account.security.currentPasswordPlaceholder')} onChange={(e) => setCurrentPw(e.target.value)} />
        <p className="dk-hint">{t('account.security.currentPasswordDescription')}</p>
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor="ac-new">{t('account.security.newPassword')}</label>
        <input
          id="ac-new" type="password" className="dk-input" value={newPw} autoComplete="new-password" required disabled={saving}
          placeholder={t('account.security.newPasswordPlaceholder')}
          onChange={(e) => { setNewPw(e.target.value); setWeakWarning(''); setAcknowledgeWeak(false) }}
        />
        <p className="dk-hint">{t('account.security.newPasswordDescription')}</p>
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor="ac-confirm">{t('account.security.confirmPassword')}</label>
        <input id="ac-confirm" type="password" className="dk-input" value={confirmPw} autoComplete="new-password" required disabled={saving} placeholder={t('account.security.confirmPasswordPlaceholder')} onChange={(e) => setConfirmPw(e.target.value)} />
        <p className="dk-hint">{t('account.security.confirmPasswordDescription')}</p>
      </div>
      {weakWarning && (
        <div role="alert" className="us-weak">
          <p className="us-weak__text">{weakWarning}</p>
          <label className="dk-choice">
            <input type="checkbox" className="dk-check" checked={acknowledgeWeak} disabled={saving} onChange={(e) => setAcknowledgeWeak(e.target.checked)} />
            {t('account.security.useAnyway')}
          </label>
        </div>
      )}
      <div className="ac-actions">
        <Button type="submit" variant="primary" busy={saving} disabled={!currentPw || !newPw || !confirmPw}>
          {saving ? t('account.security.changing') : t('account.security.changePassword')}
        </Button>
      </div>
    </form>
  )
}

// The cached prompts of the caller: the disk prompt cache keeps the prompt
// tokens and the model state of long prompts. The user deletes them here;
// DELETE /api/prompt-cache/mine also deletes those of the user's client keys.
function PromptCacheTab({ addToast }) {
  const { t } = useTranslation('auth')
  const [confirm, setConfirm] = useState(false)
  const [clearing, setClearing] = useState(false)

  const clear = async () => {
    setClearing(true)
    try {
      const res = await promptCacheApi.clearMine()
      addToast(t('account.promptCache.cleared', { count: res?.files || 0 }), 'success')
    } catch (err) {
      addToast(err.message || t('account.promptCache.failed'), 'error')
    } finally {
      setClearing(false)
      setConfirm(false)
    }
  }

  return (
    <div className="ac-form" data-testid="account-prompt-cache">
      <p className="ac-hint">{t('account.promptCache.intro')}</p>
      <p className="ac-hint">{t('account.promptCache.retention')}</p>
      <div className="ac-actions">
        <Button variant="danger" busy={clearing} onClick={() => setConfirm(true)} data-testid="account-prompt-cache-clear">
          {t('account.promptCache.clear')}
        </Button>
      </div>
      <ConfirmDialog
        open={confirm}
        danger
        title={t('account.promptCache.confirmTitle')}
        message={t('account.promptCache.confirmBody')}
        confirmLabel={t('account.promptCache.clear')}
        pending={clearing}
        onConfirm={clear}
        onCancel={() => setConfirm(false)}
      />
    </div>
  )
}

// The caller's own use over the last 30 days and the limits an admin set on
// them. The full page, with every window and the cost estimate, is Usage.
function UsageTab() {
  const { t } = useTranslation('auth')
  const load = useLoad(() => Promise.all([
    usageApi.getMyUsage('month'),
    usageApi.getMyQuotas().catch(() => ({ quotas: [] })),
  ]).then(([usage, q]) => ({ usage, quotas: q?.quotas || [] })), [])

  if (load.status === 'loading') return <SkeletonRows count={3} />
  if (load.status === 'error') {
    return <LoadError title={t('account.usage.loadFailedTitle')} error={load.error} onRetry={load.retry} />
  }
  const state = load.data
  const buckets = state.usage?.usage || []
  const totals = totalsOf(buckets)
  const byModel = groupUsage(buckets, 'model').sort((a, b) => b.total - a.total).slice(0, 8)
  const max = Math.max(1, ...byModel.map(r => r.total))

  return (
    <div className="ac-usage" data-testid="account-usage">
      <p className="ac-usage__lede">
        {t('account.usage.lede')} <Link className="dk-link" to="/app/usage">{t('account.usage.openFull')}</Link>
      </p>
      <dl className="ac-figures">
        <div className="ac-figure"><dt>{t('account.usage.requests')}</dt><dd data-testid="usage-requests">{compactCount(totals.requests)}</dd></div>
        <div className="ac-figure"><dt>{t('account.usage.tokensIn')}</dt><dd>{compactCount(totals.prompt)}</dd></div>
        <div className="ac-figure"><dt>{t('account.usage.tokensOut')}</dt><dd>{compactCount(totals.completion)}</dd></div>
      </dl>

      {byModel.length === 0 ? (
        <EmptyState variant="no-results" title={t('account.usage.none')} />
      ) : (
        <ul className="dk-hbars" aria-label={t('account.usage.byModel')}>
          {byModel.map(r => (
            <li key={r.id} className="dk-hbar">
              <span className="dk-hbar-name dk-mono" title={r.name}>{r.name}</span>
              <span className="dk-hbar-track"><span className="dk-hbar-fill" style={{ '--dk-w': `${Math.max(2, (r.total / max) * 100)}%` }} /></span>
              <span className="dk-hbar-value">{compactCount(r.total)}</span>
            </li>
          ))}
        </ul>
      )}

      <h2 className="ac-h2">{t('account.usage.limits')} <span className="ac-sub">{t('account.usage.limitsSub')}</span></h2>
      {state.quotas.length === 0 ? (
        <p className="ac-hint">{t('account.usage.noLimits')}</p>
      ) : (
        <ul className="ac-limits" data-testid="account-limits">
          {state.quotas.flatMap(q => {
            const where = `${q.model || t('account.usage.allModels')}, `
            const per = `per ${WINDOW_WORDS[q.window] || q.window}`
            const rows = []
            if (q.max_total_tokens != null) rows.push({ id: `${q.id}-t`, text: `${where}${t('account.usage.tokens')} ${per}`, cur: q.current_total_tokens || 0, max: q.max_total_tokens, q })
            if (q.max_requests != null) rows.push({ id: `${q.id}-r`, text: `${where}${t('account.usage.requests').toLowerCase()} ${per}`, cur: q.current_requests || 0, max: q.max_requests, q })
            return rows
          }).map(r => {
            const pct = r.max > 0 ? Math.min(100, Math.round((r.cur / r.max) * 100)) : 0
            return (
              <li key={r.id} className="ac-limit">
                <span className="ac-limit__text">{r.text}</span>
                <span className={`dk-progress${pct >= 90 ? ' dk-progress--error' : ''}`} role="progressbar" aria-label={r.text} aria-valuemin="0" aria-valuemax="100" aria-valuenow={pct} style={{ '--dk-value': `${pct}%` }}>
                  <span className="dk-progress-bar" />
                </span>
                <span className="ac-limit__value">{compactCount(r.cur)} of {compactCount(r.max)}</span>
                {r.q.resets_at && <span className="ac-limit__reset">{t('account.usage.resets', { when: timeUntil(r.q.resets_at) })}</span>}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}

export default function Account() {
  const { addToast } = useOutletContext()
  const { t } = useTranslation('auth')
  const { authEnabled, user, hasFeature } = useAuth()
  const [params, setParams] = useSearchParams()
  // Without accounts there is one user: the tabs of the well-known files still
  // apply, the account tabs do not. Those tabs need the chats, which hold the files.
  const filesTabs = hasFeature ? hasFeature('chats') : true
  // My devices: a device paired there signs in as the user, so it needs an
  // account, the feature p2p_pair, and a server that shares over P2P.
  const canPair = Boolean(authEnabled && user && hasFeature?.('p2p_pair'))
  const pairing = useLoad(() => (canPair ? myP2PApi.me() : Promise.resolve(null)), [canPair])
  const pairingOn = canPair && pairing.status === 'ready' && pairing.data?.available === true
  const tabs = TABS.filter(x => (authEnabled || x.files) && (!x.files || x.browser || filesTabs) && (!x.pairing || pairingOn))
  const first = tabs[0]?.id
  const tab = tabs.some(x => x.id === params.get('tab')) ? params.get('tab') : first

  if (tabs.length === 0) {
    return (
      <Page width="medium" className="ac-page">
        <EmptyState variant="unavailable" icon="user-settings" title={t('account.unavailable')} body={t('account.unavailableText')} />
      </Page>
    )
  }

  const select = (id) => setParams(id === first ? {} : { tab: id }, { replace: true })

  return (
    <Page width="medium" className={`ac-page${WIDE_TABS.has(tab) ? ' ac-page--wide' : ''}`} data-testid="account-page">
      <PageHeader
        title={t('account.title')}
        supporting={t(authEnabled ? 'account.subtitle' : 'account.subtitleLocal')}
        actions={authEnabled ? <span className="ac-me">{user?.name || user?.email} · {user?.role}</span> : null}
      />

      <Tabs label={t('account.title')} idPrefix="ac" value={tab} onChange={select} items={tabs.map(x => ({ id: x.id, label: t(x.labelKey) }))} />

      <div className="dk-tabpanel" role="tabpanel" id={`ac-panel-${tab}`} aria-labelledby={`ac-tab-${tab}`}>
        {tab === 'profile' && <ProfileTab addToast={addToast} />}
        {tab === 'security' && <SecurityTab addToast={addToast} />}
        {tab === 'keys' && <ApiKeysPanel addToast={addToast} intro={t('keys.accountIntro')} connect />}
        {tab === 'usage' && <UsageTab />}
        {tab === 'devices' && <MyDevicesPanel me={pairing} isAdmin={user?.role === 'admin'} addToast={addToast} />}
        {tab === 'cache' && <PromptCacheTab addToast={addToast} />}
        {tab === 'about' && <AboutYouTab />}
        {tab === 'memory' && <MemorySettings addToast={addToast}><MemoryTab addToast={addToast} embedded /></MemorySettings>}
        {tab === 'appearance' && <AppearanceTab />}
        {tab === 'defaults' && <DefaultsTab />}
        {tab === 'navigation' && <NavigationTab />}
        {tab === 'slots' && <SlotsTab />}
        {tab === 'strings' && <StringsTab />}
        {tab === 'sound' && <SoundTab />}
      </div>
    </Page>
  )
}
