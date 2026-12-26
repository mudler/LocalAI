import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { OUTCOMES } from '../../utils/changes'

// How each outcome looks: the chip and the tile of a row.
export const OUTCOME_LOOK = {
  done: { tone: 'ok', icon: 'check', tile: 'ok' },
  failed: { tone: 'error', icon: 'alert-circle', tile: 'error' },
  rolled_back: { tone: 'warn', icon: 'history', tile: 'warn' },
  unconfirmed: { tone: 'warn', icon: 'help-circle', tile: 'warn' },
  skipped: { tone: 'idle', icon: 'minus' },
  cancelled: { tone: 'idle', icon: 'close' },
}

// "Installed whisper", "llama-cpp was rolled back". An install or a removal
// that ended in a way only an update has reads as a failure.
export function itemTitle(item, t) {
  const action = item.action === 'stage' ? 'install' : item.action
  const known = action === 'update' || ['done', 'failed', 'cancelled'].includes(item.outcome)
  return t(`entry.${action}.${known ? item.outcome : 'failed'}`, { name: item.name })
}

export function entryTitle(entry, t) {
  return entry.items.length === 1 ? itemTitle(entry.items[0], t) : t('entry.updates', { count: entry.items.length })
}

// "2 done, 1 rolled back" from countOutcomes.
export function countWords(counts, t) {
  return OUTCOMES.filter(o => counts[o] > 0).map(o => t(`count.${o}`, { count: counts[o] })).join(', ')
}

// Dates, times and durations in the language of the page.
export function useTimeWords() {
  const { i18n } = useTranslation()
  const language = i18n.language
  return useMemo(() => {
    const make = (Kind, options) => {
      try { return new Kind(language, options) } catch { return new Kind('en', options) }
    }
    const time = make(Intl.DateTimeFormat, { hour: '2-digit', minute: '2-digit' })
    const weekday = make(Intl.DateTimeFormat, { weekday: 'long' })
    const date = make(Intl.DateTimeFormat, { weekday: 'short', day: 'numeric', month: 'short' })
    const shortDate = make(Intl.DateTimeFormat, { day: 'numeric', month: 'short' })
    const relative = make(Intl.RelativeTimeFormat, { numeric: 'auto' })
    const unit = (value, name) => make(Intl.NumberFormat, { style: 'unit', unit: name, unitDisplay: 'short' }).format(value)
    const first = s => s.charAt(0).toLocaleUpperCase(language) + s.slice(1)
    // "Today", "Yesterday", "Friday", and from a week on only the date.
    const dayName = ({ day, ago }) => (ago <= 1 ? first(relative.format(-ago, 'day')) : ago < 7 ? first(weekday.format(day)) : '')
    return {
      time: iso => time.format(new Date(iso)),
      day: ({ day, ago }) => ({ name: dayName({ day, ago }), date: ago >= 2 && ago < 7 ? shortDate.format(day) : date.format(day) }),
      // "08:40" for today, "Yesterday, 17:20", "Friday, 14:05", "Dec 11".
      short: ({ day, ago, at }) => (ago === 0 ? time.format(new Date(at)) : ago < 7 ? `${dayName({ day, ago })}, ${time.format(new Date(at))}` : shortDate.format(day)),
      duration: (seconds) => {
        if (seconds < 1) return `< ${unit(1, 'second')}`
        const h = Math.floor(seconds / 3600)
        const m = Math.floor((seconds % 3600) / 60)
        const s = seconds % 60
        return [h && unit(h, 'hour'), m && unit(m, 'minute'), !h && s && unit(s, 'second')].filter(Boolean).join(' ')
      },
    }
  }, [language])
}
