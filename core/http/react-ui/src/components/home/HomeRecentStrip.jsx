import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { agoParts } from '../../utils/homeConversations'
import './homeCustomise.css'

// The recent chats as a strip: one row of up to four cards, each with the
// title, the model and how long ago the chat was used. It is the default
// layout of "Jump back in"; the list is HomeResume.
//
//   items     resumeItems(...), newest first
//   onResume  (chat) opens a chat
//   onAll     opens the whole history
export const STRIP_CARDS = 4

export default function HomeRecentStrip({ items, onResume, onAll }) {
  const { t, i18n } = useTranslation('home')
  const ago = useMemo(() => new Intl.RelativeTimeFormat(i18n.language, { numeric: 'auto', style: 'short' }), [i18n.language])
  const shown = items.slice(0, STRIP_CARDS)
  return (
    <section className="home-resume home-strip-chats" aria-labelledby="home-resume-title" data-flip="recent" data-layout="strip">
      <div className="home-resume__head">
        <h2 id="home-resume-title">{t('jump.heading')}</h2>
        {onAll && (
          <button type="button" className="home-ghost home-resume__all" onClick={onAll} data-testid="home-all-chats">
            {t('jump.allChats')}
          </button>
        )}
      </div>
      <ul className="hc-strip">
        {shown.map((c) => {
          const when = agoParts(c.updatedAt)
          return (
            <li key={c.id} className="hc-strip__item" data-flip={c.id} data-testid="home-conversation">
              <button type="button" className="hc-card" onClick={() => onResume(c)}>
                <span className="hc-card__title">{c.title}</span>
                <span className="hc-card__foot">
                  <span className="hc-card__model">{c.model || t('jump.noModel')}</span>
                  <span className="hc-card__time">{ago.format(when.value, when.unit)}</span>
                </span>
              </button>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
