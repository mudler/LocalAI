/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The figures of a storage category, its bar and the list of deletions. The
// Storage group of Settings and the Storage tab of a worker draw the same.
import { useTranslation } from 'react-i18next'
import { agoText, bytes, floorBytes, overLimit, percentOf, spanText } from '../../utils/storageReclaim'
import './storage.css'

// `textId` names the words of the category: models, outputs, staged or staging.
export function Facts({ category, textId = category.category }) {
  const { t, i18n } = useTranslation('admin')
  const lang = i18n.language
  const num = (n) => n.toLocaleString(lang)
  const { limits = {}, enabled, used_bytes: used, item_count: items, protected_count: kept } = category
  const max = limits.max_size_bytes
  const floor = floorBytes(category)
  const free = category.disk_total_bytes > 0
    ? t('storage.facts.disk', { free: bytes(category.disk_free_bytes), total: bytes(category.disk_total_bytes) })
    : null
  const count = t(`storage.facts.${textId}`, { count: items, n: num(items) })
  const protectedText = kept > 0 ? t('storage.facts.protected', { count: kept, n: num(kept) }) : null
  const counted = [count, protectedText].filter(Boolean).join(', ')

  let parts
  if (!enabled) {
    parts = [counted, free, t('storage.facts.off')]
  } else {
    parts = [
      counted,
      max > 0 ? t('storage.facts.limit', { limit: bytes(max) }) : t('storage.facts.noLimit'),
      free && floor > 0
        ? `${free}, ${t('storage.facts.floor', { floor: bytes(floor) })}${limits.min_free_percent ? ` (${limits.min_free_percent}%)` : ''}`
        : free,
      limits.ttl_seconds > 0 ? t(`storage.facts.ttl_${textId}`, { span: spanText(limits.ttl_seconds, lang) }) : null,
    ]
  }
  return (
    <p className="stg-facts" data-testid="storage-facts">
      <strong>{bytes(used)}</strong>{' '}{parts.filter(Boolean).join(' · ')}
    </p>
  )
}

// The disk that holds the category: what the category uses of it, and a mark
// at its size limit.
export function Bar({ category, title }) {
  const { t } = useTranslation('admin')
  const total = category.disk_total_bytes
  if (!(total > 0)) return null
  const max = category.enabled ? category.limits?.max_size_bytes : 0
  const over = overLimit(category)
  const segment = { '--dk-w': `${percentOf(category.used_bytes, total)}%` }
  const mark = { '--dk-at': `${percentOf(max, total)}%` }
  const label = t('storage.bar.label', { name: title, used: bytes(category.used_bytes), total: bytes(total) })
  return (
    <>
      <div className="dk-meter stg-meter" role="img" aria-label={label}>
        <span className={`dk-meter-seg${over ? ' dk-meter-seg--warn' : ''}`} style={segment} />
        {max > 0 && max <= total && <span className="dk-meter-limit" style={mark} />}
      </div>
      {max > 0 && max <= total && <p className="stg-hint">{t('storage.bar.legend', { total: bytes(total) })}</p>}
    </>
  )
}

export function RecentDeletions({ events, hint, nameOf }) {
  const { t, i18n } = useTranslation('admin')
  const lang = i18n.language
  if (!events?.length) return null
  return (
    <section data-testid="storage-events">
      <h3 className="st-h3">{t('storage.events.title')}</h3>
      <div className="dk-table-wrap stg-events__wrap">
        <table className="dk-table dk-table--compact stg-table stg-events">
          <thead>
            <tr>
              <th>{t('storage.events.when')}</th>
              <th>{t('storage.events.item')}</th>
              <th className="dk-num">{t('storage.size')}</th>
              <th>{t('storage.lastUsed')}</th>
              <th>{t('storage.events.reason')}</th>
            </tr>
          </thead>
          <tbody>
            {events.map((e, i) => (
              <tr key={`${e.time}-${e.id}-${i}`}>
                <td className="stg-events__when">{new Date(e.time).toLocaleString(lang, { dateStyle: 'medium', timeStyle: 'short' })}</td>
                <td className="stg-events__item">
                  <span className="stg-name">{e.id}</span>
                  <span className="stg-sub">{nameOf ? nameOf(e.category) : t(`storage.category.${e.category}`)}</span>
                </td>
                <td className="dk-num">{bytes(e.size_bytes)}</td>
                <td className="stg-events__used">{agoText(e.last_used, lang)}</td>
                <td className="stg-events__reason">{t(`storage.reasonShort.${e.reason}`)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="stg-hint">{hint || t('storage.events.hint')}</p>
    </section>
  )
}
