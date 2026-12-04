// eslint-disable-next-line no-unused-vars
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
// eslint-disable-next-line no-unused-vars
import Tag from './Tag'
import './picker.css'

// The picks of a multiple choice, as removable chips drawn above their picker.
// Props: README.md, "PickedChips".
export default function PickedChips({ items, onRemove, label, disabled = false }) {
  const { t } = useTranslation('common')
  const listRef = useRef(null)
  if (!items.length) return null

  // The button pressed goes away with its chip. Focus moves to a neighbour; after
  // the last one to the picker, else the checked choice beside the list, else
  // the block itself, so a keyboard user does not fall back to the page.
  const remove = (id, index) => {
    const buttons = listRef.current?.querySelectorAll('button')
    const block = listRef.current?.parentElement
    let next = buttons?.[index + 1] || buttons?.[index - 1]
      || block?.querySelector('[aria-haspopup="listbox"]')
      || block?.querySelector('[role="radio"][aria-checked="true"]:not(:disabled)')
    if (!next && block) {
      block.tabIndex = -1
      next = block
    }
    next?.focus()
    onRemove(id)
  }

  return (
    <ul ref={listRef} className="home-pick__chips" aria-label={label}>
      {items.map((item, i) => (
        <li key={item.id} className="home-pick__tag" title={item.label}>
          {item.icon && <span className="home-pick__glyph" aria-hidden="true">{item.icon}</span>}
          {item.mono ? <code>{item.label}</code> : <span className="home-pick__name">{item.label}</span>}
          {item.missing && <Tag tone="warn">{t('picker.notInstalled')}</Tag>}
          <button type="button" className="home-pick__remove" disabled={disabled}
            aria-label={t('picker.removeNamed', { name: item.label })}
            onClick={() => remove(item.id, i)}>
            <Icon name="close" />
          </button>
        </li>
      ))}
    </ul>
  )
}
