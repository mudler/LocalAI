/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import { apiUrl } from '../../utils/basePath'
import { AppIcon } from './AddonBits'

// What needs a person, as one slim strip over the list: overlapping avatars of
// the add-ons, a count and one sentence that names them. One item shows its
// own sentence and its action in the strip. Several show the count and a
// "Review all" button that opens a list with one line and one action per
// add-on. The strip only moves the information of the old banners; each line
// keeps its own action and test hooks.
//
//   items  [{ key, id, icon, name, sentence, detail, kind, action, testId, data }]
//          sentence is the short words of the strip, detail the longer words of
//          the line. action is { label, ariaLabel, onClick, primary, disabled, testId }.
export default function AttentionStrip({ items }) {
  const { t } = useTranslation('addons')
  const listId = useId()
  const [open, setOpen] = useState(false)
  if (items.length === 0) return null
  const single = items.length === 1
  const avatars = items.slice(0, 4)
  return (
    <section className="ao-attention" aria-label={t('attention.label')} data-testid="addons-attention" data-count={items.length}>
      <div className="ao-attention__bar">
        <span className="ao-attention__avatars" aria-hidden="true">
          {avatars.map(item => <AppIcon key={item.key} src={item.icon ? apiUrl(item.icon) : ''} id={item.id} name={item.name} size={24} />)}
        </span>
        {single ? (
          <Line item={items[0]} inline />
        ) : (
          <>
            <p className="ao-attention__text">
              <b>{t('attention.count', { count: items.length })}</b>
              <span className="ao-attention__names">{items.map(item => item.sentence).join(' · ')}</span>
            </p>
            <Button size="sm" onClick={() => setOpen(o => !o)} aria-expanded={open} aria-controls={listId} data-testid="attention-review-all">
              {open ? t('attention.hide') : t('attention.reviewAll')}
            </Button>
          </>
        )}
      </div>
      {!single && open && (
        <ul id={listId} className="ao-attention__list" data-testid="attention-list">
          {items.map(item => <li key={item.key}><Line item={item} /></li>)}
        </ul>
      )}
    </section>
  )
}

function Line({ item, inline = false }) {
  const { action } = item
  return (
    <div className={`ao-attention__line${inline ? ' ao-attention__line--inline' : ''}`} data-testid={item.testId} data-app={item.id} {...item.data}>
      <p className="ao-attention__text">
        <b>{item.sentence}</b>{item.detail && <span className="ao-attention__detail"> {item.detail}</span>}
      </p>
      {action && <Button size="sm" variant={action.primary ? 'primary' : 'secondary'} disabled={action.disabled} onClick={action.onClick} aria-label={action.ariaLabel} data-testid={action.testId}>{action.label}</Button>}
    </div>
  )
}
