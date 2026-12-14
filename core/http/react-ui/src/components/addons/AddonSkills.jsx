/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button, Callout, Switch } from '../ui'
import { chatBuiltinToolsApi } from '../../utils/api'
import { createHostSettingsClient } from '../../utils/hostSettingsClient'
import { createAddonsApi } from '../../utils/addonsApi'
import { apiUrl } from '../../utils/basePath'
import { useHostSettings } from '../../hooks/useHostSettings'
import { skillDeclarationLabel } from '../../utils/chatSkills'
import { skillsOf } from './addonState'

// The skills an add-on ships, on its page: each name, and whether it
// provides a document slot or replaces a remaining built-in. For an administrator, a skill that
// several add-ons replace has a switch: on, this add-on serves it in the
// chats; off, the next add-on that replaces it does. The choice is the pin of
// Settings > Tools (chats_tool_providers), so both places show the same.
const ownerClient = createHostSettingsClient({ api: createAddonsApi({ base: apiUrl }) })

export default function AddonSkills({ app, isAdmin }) {
  const owner = useHostSettings(ownerClient, app.id)
  const { t } = useTranslation('addons')
  const skills = skillsOf(app)
  const replaces = skills.some(s => s.replaces)
  const [rows, setRows] = useState({})

  const load = useCallback(() => {
    if (!isAdmin || !replaces) return () => {}
    let live = true
    chatBuiltinToolsApi.list()
      .then(res => { if (live) setRows(Object.fromEntries((res?.skills || []).map(r => [r.id, r]))) })
      .catch(() => { if (live) setRows({}) })
    return () => { live = false }
  }, [isAdmin, replaces])
  useEffect(() => load(), [load, app.id])

  if (skills.length === 0) return null

  const choose = async (name, on) => {
    const row = rows[name]
    if (!row) return
    const pins = { ...owner.draft.chats_tool_providers }
    if (on) pins[name] = app.id
    else delete pins[name]
    owner.setDraft({ ...owner.draft, chats_tool_providers: pins })
    await owner.save({ chats_tool_providers: { [name]: on ? app.id : null } })
  }

  // A choice the owner could not take stays in the draft until it is applied.
  const unapplied = owner.snapshot && !owner.error && JSON.stringify(owner.draft.chats_tool_providers) !== JSON.stringify(owner.snapshot.policy.chats_tool_providers)
  const apply = () => {
    const before = owner.snapshot.policy.chats_tool_providers, after = owner.draft.chats_tool_providers
    const patch = Object.fromEntries([...new Set([...Object.keys(before), ...Object.keys(after)])].filter(k => before[k] !== after[k]).map(k => [k, after[k] ?? null]))
    return owner.save({ chats_tool_providers: patch })
  }

  return (
    <section className="ao-pane__section" aria-labelledby="ao-pane-skills" data-testid="app-skills">
      <h3 className="ao-section__title" id="ao-pane-skills">{t('skills.title', { count: skills.length })}</h3>
      <ul className="ao-adds">
        {skills.map(s => (
          <SkillItem key={s.name} skill={s} app={app} row={rows[s.name] && owner.draft ? { ...rows[s.name], provider: owner.draft.chats_tool_providers[s.name] || rows[s.name].default || rows[s.name].candidates[0] } : undefined} busy={!isAdmin || owner.busy || !!owner.error || !owner.snapshot} onChoose={choose} />
        ))}
      </ul>
      {owner.error && (
        <Callout
          tone="error" role="alert" testId="app-skills-error"
          actions={(
            <>
              <Button size="sm" onClick={owner.reload} disabled={owner.busy}>{t('ownerPolicy.reload')}</Button>
              {owner.uncertain && <Button size="sm" onClick={() => owner.save({})} disabled={owner.busy}>{t('ownerPolicy.retry')}</Button>}
            </>
          )}
        >
          {owner.error.kind === 'revision_conflict' ? t('ownerPolicy.conflict') : `${t(owner.uncertain ? 'ownerPolicy.uncertain' : 'ownerPolicy.unavailable')} ${owner.error.message}`}
        </Callout>
      )}
      {unapplied && (
        <div><Button size="sm" onClick={apply} disabled={owner.busy}>{t('ownerPolicy.apply')}</Button></div>
      )}
    </section>
  )
}

function SkillItem({ skill, app, row, busy, onChoose }) {
  const { t } = useTranslation('addons')
  const labelId = useId()
  const serves = row ? row.provider === app.id : false
  const several = row && row.candidates.length > 1
  return (
    <li data-testid={`app-skill-${skill.name}`} className="ao-skill">
      <Icon name="book" aria-hidden="true" />
      <span className="ao-skill__text">
        <span className="dk-mono">{skill.name}</span>
        {skill.replaces && <span className="ao-quiet"> · {t(`skills.${skillDeclarationLabel(skill)}`, { skill: skill.name })}</span>}
        {row && !several && <span className="ao-quiet"> · {serves ? t('skills.serves') : t('skills.notServing')}</span>}
      </span>
      {several && (
        <span className="ao-skill__switch">
          <Switch checked={serves} disabled={busy} labelledBy={labelId} onChange={(on) => onChoose(skill.name, on)} testId={`app-skill-${skill.name}-switch`} />
          <span id={labelId} className="ao-quiet">{t('skills.serveIn', { skill: skill.name })}</span>
        </span>
      )}
    </li>
  )
}
