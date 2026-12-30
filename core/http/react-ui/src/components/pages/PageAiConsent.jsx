/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button, Callout, Tag } from '../ui'
import { limitsText } from '../../utils/pageAi'

// The card a page with AI grants waits behind. It lists each grant, says whose
// account it runs on (the viewer's own, or the author's, with the limits the
// author set), that an author's agent is one shared agent whose author reads
// it, that the chat asks before each message and that the page may change
// with its answers, and that an agent runs with its own tools and skills and a
// chat with the tools of the viewer's chats, acting with the access of the
// account the call runs on. Allow
// starts the page with its AI on; Open without AI starts it with every call
// refused (no_access). The choice binds to this version of the page.
//
//   grants   normalized grants of the page
//   changed  an earlier version was allowed and the code changed since
//   own      the viewer is the page's author, so author-mode grants run on their own account
//   author   name of the person whose account author-mode grants use
export default function PageAiConsent({ grants, changed = false, own = false, author = '', onAllow, onWithout }) {
  const { t } = useTranslation('pages')
  const who = author || t('ai.someone')
  const sharedAgent = grants.some((g) => g.mode === 'author' && g.kind === 'agent')
  const talks = grants.some((g) => g.kind !== 'model')
  const kindLabel = (g) => t(`ai.kind.${g.kind}`)
  return (
    <div className="pg-blocked pg-ai" role="group" aria-labelledby="pg-ai-title" data-testid="page-ai-consent" data-state={changed ? 'changed' : 'first'}>
      <span className="pg-blocked__icon" aria-hidden="true"><Icon name="sparkles" /></span>
      <h2 className="pg-blocked__title" id="pg-ai-title">{changed ? t('ai.consent.changedTitle') : t('ai.consent.title')}</h2>
      <p className="pg-blocked__body">{changed ? t('ai.consent.changedBody') : t('ai.consent.body')}</p>
      <ul className="pg-ai__list" data-testid="page-ai-grants">
        {grants.map((g) => (
          <li key={`${g.kind}:${g.id || ''}`} className="pg-ai__item" data-mode={g.mode}>
            <span className="pg-ai__what">
              <strong>{g.id || kindLabel(g)}</strong>
              {g.id && <span className="pg-ai__kind">{kindLabel(g)}</span>}
            </span>
            {g.mode === 'author'
              ? <Tag tone="warn" icon="user" testId="page-ai-badge-author">{own ? t('ai.runsOn.authorOwn') : t('ai.runsOn.author', { author: who })}</Tag>
              : <Tag icon="user" testId="page-ai-badge-viewer">{t('ai.runsOn.viewer')}</Tag>}
            {g.mode === 'author' && <span className="pg-ai__limits" data-testid="page-ai-limits">{limitsText(g.limits, t)}</span>}
            {g.kind === 'chat' && <p className="pg-ai__note" data-testid="page-ai-chat-note">{t('ai.consent.chatNote')} {t('ai.consent.chatTools')}</p>}
            {g.kind === 'agent' && <p className="pg-ai__note" data-testid="page-ai-agent-tools">{g.mode === 'author' && !own ? t('ai.consent.agentToolsAuthor', { author: who }) : t('ai.consent.agentTools')}</p>}
            {g.kind === 'agent' && g.mode === 'author' && !own && <p className="pg-ai__note" data-testid="page-ai-author-reads">{t('ai.consent.authorReads', { author: who })}</p>}
          </li>
        ))}
      </ul>
      {sharedAgent && <Callout tone="info" testId="page-ai-shared-agent">{t('ai.sharedAgent')}</Callout>}
      {talks && <p className="pg-ai__note" data-testid="page-ai-tools">{t('ai.consent.tools')}</p>}
      <div className="pg-blocked__acts">
        <Button variant="primary" size="sm" onClick={onAllow} data-testid="page-ai-allow">{t('ai.consent.allow')}</Button>
        <Button variant="ghost" size="sm" onClick={onWithout} data-testid="page-ai-without">{t('ai.consent.without')}</Button>
      </div>
    </div>
  )
}
