// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import { Button, Callout, Tag } from '../ui'
import Switch from '../ui/Switch'
import { useModels } from '../../hooks/useModels'
import { chatAgentsApi, pagesApi } from '../../utils/api'
import { DEFAULT_LIMITS, MAX_DAILY_TOKENS, MAX_RATE_PER_MINUTE, grantKey, limitsText, normalizeGrants } from '../../utils/pageAi'
import { grantProblem, grantRows, hasChat, newGrant, publishBody, saveGrants, withChat } from '../../utils/pageGrants'

// The kinds of the access list; the chat has its own switch.
const LIST_KINDS = ['model', 'agent']

// "What can this page use?" for one of the person's own pages: the switch
// "Let this page chat with the assistant" (the chat grant), the list of AI
// access to models and agents (what, who it runs as, limits, publish, remove
// or revoke) and Add access. A change of the grants is a change of page.json,
// so it is a new version of the page: the sheet publishes the author grants
// again afterwards, and the viewers are asked again. A page with no grants
// gets the chat grant with the first access added here, unless the person
// switched it off.
//
//   page      { name, title, grants }
//   onChanged called after a change was saved, so the page reloads
//   close
export default function PageAiSettings({ page, onChanged, close, api = pagesApi }) {
  const { t } = useTranslation('pages')
  const [state, setState] = useState({ status: 'loading', declared: [], published: [], hash: '', error: '' })
  // Whether a page that declares nothing yet gets the chat grant with its
  // first access: on unless the person switched it off.
  const [chatDefault, setChatDefault] = useState(true)
  const [adding, setAdding] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [draft, setDraft] = useState({ kind: 'model', id: '', mode: 'viewer', rate: '', tokens: '' })
  const { models } = useModels()
  const [agents, setAgents] = useState([])

  const read = useCallback(async () => {
    try {
      const res = await api.grants(page.name)
      const declared = normalizeGrants(res?.declared)
      setState({ status: 'ready', declared, published: Array.isArray(res?.published) ? res.published : [], hash: res?.hash || '', error: '' })
    } catch (e) {
      setState({ status: 'error', declared: [], published: [], hash: '', error: e?.message || 'error' })
    }
  }, [api, page.name])
  useEffect(() => { read() }, [read])
  useEffect(() => {
    chatAgentsApi.list().then((r) => setAgents(Array.isArray(r?.agents) ? r.agents : Array.isArray(r) ? r : [])).catch(() => {})
  }, [])

  const rows = grantRows(state.declared, state.published).filter((r) => r.kind !== 'chat')
  const hasAuthor = rows.some((r) => r.mode === 'author')
  const empty = state.declared.length === 0
  const chatOn = empty ? chatDefault : hasChat(state.declared)
  // The author grants to publish again after a save: the ones that work now.
  // A stale one stays for the owner to publish on purpose.
  const live = new Set(rows.filter((r) => r.published).map((r) => r.key))
  const wasPublished = (list) => list.filter((g) => g.mode === 'author' && live.has(grantKey(g)))

  // Runs one change and reads the grants again.
  const run = async (fn) => {
    setBusy(true)
    setError('')
    try {
      await fn()
      await read()
      onChanged?.()
    } catch (e) {
      // 409: the page changed since the sheet read it, or it no longer
      // declares the grant; nothing was published.
      setError(e?.status === 409 ? t('ai.settings.errors.changed') : e?.message || 'error')
      if (e?.status === 409) read()
    } finally {
      setBusy(false)
    }
  }

  const add = () => {
    const grant = newGrant({ ...draft, rate: draft.rate === '' ? '' : Number(draft.rate), tokens: draft.tokens === '' ? '' : Number(draft.tokens) })
    const problem = grantProblem(grant, state.declared)
    if (problem) { setError(t(`ai.settings.errors.${problem}`)); return }
    const next = withChat([...state.declared, grant], chatOn)
    return run(async () => {
      // The author grant is the owner's own act: this click publishes it.
      await saveGrants(api, page.name, next, [...wasPublished(state.declared), ...(grant.mode === 'author' ? [grant] : [])])
      setAdding(false)
      setDraft({ kind: 'model', id: '', mode: 'viewer', rate: '', tokens: '' })
    })
  }
  const remove = (row) => run(async () => {
    const next = state.declared.filter((g) => grantKey(g) !== row.key)
    if (!row.orphan) await saveGrants(api, page.name, next, wasPublished(next))
    if (row.published || row.stale) await api.revokeGrant(page.name, row.kind, row.id)
  })
  const revoke = (row) => run(() => api.revokeGrant(page.name, row.kind, row.id))
  // The publish names the version the owner sees in this sheet: the server
  // answers 409 when the page changed since, and the sheet shows it.
  const publish = (row) => run(() => api.publishGrant(page.name, publishBody(row, state.hash)))
  const toggleChat = (on) => {
    if (empty) { setChatDefault(on); return }
    const next = withChat(state.declared, on)
    return run(() => saveGrants(api, page.name, next, wasPublished(next)))
  }

  const options = draft.kind === 'model' ? models.map((m) => m.id) : agents.map((a) => a.id || a.name)
  const kindOf = (r) => t(`ai.kind.${r.kind}`)
  // The name of the agent a row names, when it is one of the person's agents
  // and its name is not its ID already.
  const agentName = (r) => {
    if (r.kind !== 'agent') return ''
    const a = agents.find((x) => (x.id || x.name) === r.id)
    return a?.name && a.name !== r.id ? a.name : ''
  }
  // Agents and the chat run with tools that act for someone: the sheet says so.
  const usesTools = chatOn || rows.some((r) => r.kind === 'agent')

  return (
    <SideSheet
      title={t('ai.settings.title')} description={t('ai.settings.subtitle')} onClose={close} wide pending={busy}
      testId="page-ai-settings" closeLabel={t('ai.settings.close')}
      footer={<Button variant="primary" onClick={close}>{t('ai.settings.done')}</Button>}
    >
      {state.status === 'loading' && <p role="status">{t('view.loading')}</p>}
      {state.status === 'error' && <Callout tone="error" role="alert" actions={<Button size="sm" onClick={read}>{t('retry')}</Button>}>{t('ai.settings.loadFailed', { message: state.error })}</Callout>}
      {state.status === 'ready' && (
        <div className="pg-aiset">
          <label className="pg-aiset__switch" data-testid="page-ai-switch-row">
            <Switch checked={chatOn} onChange={toggleChat} disabled={busy} labelledBy="pg-aiset-switch-label" testId="page-ai-switch" />
            <span id="pg-aiset-switch-label"><strong>{t('ai.settings.chatSwitch')}</strong><br />{empty ? t('ai.settings.chatSwitchFirst') : t('ai.settings.chatSwitchHelp')}</span>
          </label>

          <h3 className="pg-aiset__heading">{t('ai.settings.listTitle')}</h3>
          {rows.length === 0 && !adding && <p className="pg-aiset__hint" data-testid="page-ai-none">{t('ai.settings.none')}</p>}
          {rows.length > 0 && (
            <table className="pg-aiset__table" data-testid="page-ai-table">
              <thead>
                <tr>
                  <th scope="col">{t('ai.settings.col.kind')}</th>
                  <th scope="col">{t('ai.settings.col.name')}</th>
                  <th scope="col">{t('ai.settings.col.runsAs')}</th>
                  <th scope="col">{t('ai.settings.col.limits')}</th>
                  <th scope="col"><span className="sr-only">{t('ai.settings.col.actions')}</span></th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.key} data-testid="page-ai-row" data-mode={r.mode}>
                    <td>{kindOf(r)}</td>
                    <td>
                      {agentName(r) ? <><strong>{agentName(r)}</strong> <code>{r.id}</code></> : r.id}
                      {r.kind === 'agent' && <span className="pg-aiset__hint" data-testid="page-ai-row-tools">{t('ai.settings.withTools')}</span>}
                    </td>
                    <td>
                      <Tag tone={r.mode === 'author' ? 'warn' : 'neutral'}>{t(`ai.mode.${r.mode}`)}</Tag>
                      {r.mode === 'author' && !r.published && <Tag tone="warn" testId="page-ai-unpublished">{t(r.stale ? 'ai.settings.stale' : 'ai.settings.notPublished')}</Tag>}
                      {r.orphan && <Tag tone="warn">{t('ai.settings.notDeclared')}</Tag>}
                    </td>
                    <td>{r.mode === 'author' ? limitsText(r.limits, t) : t('ai.settings.noLimits')}</td>
                    <td className="pg-aiset__acts">
                      {r.mode === 'author' && !r.published && !r.orphan && <Button size="sm" disabled={busy} onClick={() => publish(r)} data-testid="page-ai-publish">{t('ai.settings.publish')}</Button>}
                      {r.published && <Button size="sm" disabled={busy} onClick={() => revoke(r)} data-testid="page-ai-revoke">{t('ai.settings.revoke')}</Button>}
                      {!r.published && <Button size="sm" variant="ghost" icon="trash" disabled={busy} onClick={() => remove(r)} aria-label={t('ai.settings.removeLabel', { name: r.id || kindOf(r) })} data-testid="page-ai-remove">{t('ai.settings.remove')}</Button>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}

          {usesTools && <Callout tone="info" testId="page-ai-tools-warning">{t('ai.settings.toolsWarn')}</Callout>}
          {hasAuthor && <Callout tone="warn" title={t('ai.settings.authorWarnTitle')} testId="page-ai-author-warning">{t('ai.settings.authorWarn')} {t('ai.settings.directWarn')} {t('ai.sharedAgent')}</Callout>}

          {adding ? (
            <fieldset className="pg-aiset__form" disabled={busy} data-testid="page-ai-form">
              <legend>{t('ai.settings.add')}</legend>
              <label>{t('ai.settings.col.kind')}
                <span className="dk-select-wrap">
                  <select className="dk-select" value={draft.kind} onChange={(e) => setDraft({ ...draft, kind: e.target.value, id: '' })} data-testid="page-ai-kind">
                    {LIST_KINDS.map((k) => <option key={k} value={k}>{t(`ai.kind.${k}`)}</option>)}
                  </select>
                </span>
              </label>
              <label>{t('ai.settings.col.name')}
                <input className="dk-input" list="pg-ai-ids" value={draft.id} onChange={(e) => setDraft({ ...draft, id: e.target.value })} data-testid="page-ai-id" />
                <datalist id="pg-ai-ids">{options.map((o) => <option key={o} value={o} />)}</datalist>
              </label>
              <label>{t('ai.settings.col.runsAs')}
                <span className="dk-select-wrap">
                  <select className="dk-select" value={draft.mode} onChange={(e) => setDraft({ ...draft, mode: e.target.value })} data-testid="page-ai-mode">
                    <option value="viewer">{t('ai.mode.viewer')}</option>
                    <option value="author">{t('ai.mode.author')}</option>
                  </select>
                </span>
                <span className="pg-aiset__hint">{t(`ai.settings.modeHelp.${draft.mode}`)}</span>
              </label>
              {draft.mode === 'author' && (
                <>
                  <label>{t('ai.settings.rate')}
                    <input className="dk-input" type="number" min="1" max={MAX_RATE_PER_MINUTE} placeholder={String(DEFAULT_LIMITS.rate_per_minute)} value={draft.rate} onChange={(e) => setDraft({ ...draft, rate: e.target.value })} data-testid="page-ai-rate" />
                  </label>
                  <label>{t('ai.settings.tokens')}
                    <input className="dk-input" type="number" min="1" max={MAX_DAILY_TOKENS} placeholder={String(DEFAULT_LIMITS.daily_tokens)} value={draft.tokens} onChange={(e) => setDraft({ ...draft, tokens: e.target.value })} data-testid="page-ai-tokens" />
                  </label>
                  <Callout tone="warn" testId="page-ai-author-warning-form">{t('ai.settings.authorWarn')} {t('ai.settings.directWarn')}{draft.kind === 'agent' ? ` ${t('ai.sharedAgent')}` : ''}</Callout>
                </>
              )}
              <span className="pg-aiset__acts">
                <Button variant="primary" size="sm" onClick={add} data-testid="page-ai-save">{draft.mode === 'author' ? t('ai.settings.saveAndPublish') : t('ai.settings.save')}</Button>
                <Button variant="ghost" size="sm" onClick={() => { setAdding(false); setError('') }}>{t('ai.settings.cancel')}</Button>
              </span>
            </fieldset>
          ) : (
            <Button icon="plus" size="sm" onClick={() => setAdding(true)} data-testid="page-ai-add">{t('ai.settings.add')}</Button>
          )}
          {error && <Callout tone="error" role="alert" testId="page-ai-error">{error}</Callout>}
        </div>
      )}
    </SideSheet>
  )
}
