import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { wakeView } from '../../utils/chatLoops'

// The message with which a wait wakes the model. Nobody typed it, so it is one
// quiet line: when, how the wait ended and what it waited for. It opens to the
// checks and, on request, to the text that the model got.
//
//   wake  { end, checks, reason } of wakeOf
export default function WakeLine({ wake, text, at, id }) {
  const { t, i18n } = useTranslation('chats')
  const [open, setOpen] = useState(false)
  const [data, setData] = useState(false)
  const v = wakeView(t, wake, at, i18n.language)
  return (
    <div className="cx-wake" data-tone={v.tone} data-open={open || undefined} data-testid="wake-line" data-end={wake.end}>
      <button type="button" className="cx-wake__toggle" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen(o => !o)} data-testid="wake-toggle">
        <Icon name={v.icon} className="cx-wake__icon" />
        {v.time && <span className="cx-wake__time">{v.time}</span>}
        <span className="cx-wake__text">{v.text}</span>
        <Icon name="chevron-right" className="cx-tray__chev" />
      </button>
      {open && (
        <div className="cx-wake__body" id={id} data-testid="wake-body">
          {wake.reason && <p>{t('loops.tray.waitedFor', { reason: wake.reason })}</p>}
          {wake.checks > 0 && <p>{t('loops.wait.checked', { count: wake.checks })}</p>}
          <button type="button" className="cx-link" aria-expanded={data} onClick={() => setData(d => !d)} data-testid="wake-data-toggle">
            {t('loops.tray.data')}
          </button>
          {data && <pre className="cx-wake__data" tabIndex={0} data-testid="wake-data">{text}</pre>}
        </div>
      )}
    </div>
  )
}
