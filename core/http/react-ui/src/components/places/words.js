// The words of places, in the person's language. t is of the addons namespace.
import { deliveryProblem } from './placesModel'

export const placeWords = (t) => ({
  inbox: t('places.inbox'),
  own: t('places.own'),
  nameless: { channel: t('places.nameless.channel'), group: t('places.nameless.group'), direct: t('places.nameless.direct') },
})

export function when(iso, language) {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const today = d.toDateString() === new Date().toDateString()
  return d.toLocaleString(language, today ? { timeStyle: 'short' } : { dateStyle: 'medium', timeStyle: 'short' })
}

// The sentence of a failure. A platform's code alone says nothing to a person.
export function problemWords(result, t) {
  const { word, detail } = deliveryProblem(result)
  return detail || t(`places.problem.${word || 'failed'}`)
}

export function deliveryWords(delivery, t, language) {
  if (!delivery) return ''
  const time = when(delivery.at, language)
  return delivery.ok ? t('places.lastOk', { time }) : t('places.lastFailed', { time, reason: problemWords(delivery, t) })
}
