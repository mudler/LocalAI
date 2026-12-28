/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { memo } from 'react'
import { endingText } from '../../utils/backendRuns'
import Icon from '../Icon'
import { clockOf, CUT, shownText } from '../../utils/logLines'

const GLYPH = { error: 'alert-circle', warn: 'warning', hidden: 'lock' }

function Marked({ text, query }) {
  if (!query) return text
  const out = []
  const low = text.toLowerCase()
  let from = 0
  for (let at = low.indexOf(query); at >= 0; at = low.indexOf(query, from)) {
    out.push(text.slice(from, at), <mark key={at}>{text.slice(at, at + query.length)}</mark>)
    from = at + query.length
  }
  out.push(text.slice(from))
  return out
}

const EVENT_ICON = { crashed: 'alert-circle', stopped: 'stop', exited: 'stop', unknown: 'circle' }

// A process started or ended here.
function EventRow({ event, t, worker }) {
  const { kind, run, earlier, ms } = event
  const clock = clockOf(ms)
  const lost = kind === 'end' && !run.ended_at && run.node_id
  return (
    <div className="lx-event" data-log-event={kind} data-status={kind === 'end' ? run.status : undefined}>
      <Icon name={kind === 'start' ? 'play' : EVENT_ICON[run.status] || 'circle'} />
      {earlier && kind === 'start' && <span className="lx-event__earlier">{t('logs.run.earlier')}</span>}
      <span className="lx-event__text">{kind === 'start' ? t('logs.run.started') : lost ? t('logs.run.lastReport') : endingText(t, run)}</span>
      {worker && <span>{worker}</span>}
      {(kind === 'start' || run.ended_at) && <time dateTime={kind === 'start' ? run.started_at : run.ended_at}>{clock.time}</time>}
    </div>
  )
}

// One line, or a run of similar lines in one row.
const Row = memo(function Row({ row, t, query, times, ownTimes, streams, worker, current, marked, sameTime, onLink, onToggle }) {
  if (row.type === 'day') return <div className="lx-day">{new Date(`${row.day}T12:00:00`).toLocaleDateString(undefined, { dateStyle: 'full' })}</div>
  if (row.type === 'event') return <EventRow event={row.event} t={t} worker={worker} />
  const { line } = row
  const fold = row.type === 'fold'
  const clock = clockOf(line.ms)
  const full = shownText(line, ownTimes)
  const text = row.long && !row.open ? `${full.slice(0, CUT)}…` : full
  const body = !fold ? <Marked text={text} query={query} />
    : row.kind === 'hidden' ? t('logs.hidden')
      : row.kind === 'metadata' || row.kind === 'block' ? line.short.split(/:\s/)[0]
        : text
  return (
    <div
      className={`lx-row${fold ? ' lx-row--fold' : ''}${row.inFold ? ' lx-row--in' : ''}`}
      data-log-line
      data-seq={line.seq}
      data-level={line.level || undefined}
      data-stream={line.stream}
      data-mark={marked || undefined}
      data-current={current || undefined}
    >
      <span className="lx-row__glyph">{GLYPH[line.level] && <Icon name={GLYPH[line.level]} title={line.level === 'error' ? t('logs.levelError') : line.level === 'warn' ? t('logs.levelWarn') : undefined} />}</span>
      {times && (
        <button type="button" className="lx-row__time" data-same={sameTime || undefined} title={`${clock.day} · ${t('logs.linkLine')}`} aria-label={t('logs.linkLineAt', { time: `${clock.time}.${clock.ms}` })} onClick={() => onLink(line)}>
          {clock.time}<i>.{clock.ms}</i>
        </button>
      )}
      {worker && <span className="lx-row__worker" title={worker}>{worker}</span>}
      {streams && <span className="lx-row__stream">{line.stream}</span>}
      <span className="lx-row__text">
        {body}
        {fold && (row.kind === 'hidden'
          ? <span className="lx-row__note"> {t('logs.foldHidden', { count: row.lines.length })}</span>
          : (
            <button type="button" className="lx-row__more" aria-expanded={row.open} onClick={() => onToggle(row.key)}>
              <Icon name={row.open ? 'chevron-up' : 'chevron-down'} />
              {t(`logs.fold.${row.kind}`, { count: row.lines.length })}
            </button>
          ))}
        {row.long && (
          <button type="button" className="lx-row__more" aria-expanded={row.open} onClick={() => onToggle(row.key)}>
            <Icon name={row.open ? 'chevron-up' : 'chevron-down'} />
            {t('logs.fold.long', { count: full.length - CUT })}
          </button>
        )}
      </span>
    </div>
  )
})

// Rows are drawn in chunks, so the browser skips the ones out of sight
// (content-visibility in logs.css) and React the ones that did not change.
const CHUNK = 80

const Chunk = memo(function Chunk({ rows, before, currentSeq, markSeq, nameOf, ...rest }) {
  let last = before
  return (
    <div className="lx-chunk">
      {rows.map(row => {
        const time = row.line ? clockOf(row.line.ms).time : ''
        const same = time !== '' && time === last
        last = time
        const seq = row.type === 'line' ? row.line.seq : 0
        return <Row key={row.key} row={row} sameTime={same} current={seq !== 0 && seq === currentSeq} marked={seq !== 0 && seq === markSeq} worker={nameOf && (row.line || row.event) ? nameOf(row.line || row.event) : ''} {...rest} />
      })}
    </div>
  )
}, (a, b) => {
  for (const key of Object.keys(b)) {
    if (key === 'rows') {
      if (a.rows.length !== b.rows.length || a.rows.some((r, i) => !sameRow(r, b.rows[i]))) return false
    } else if (key === 'currentSeq' || key === 'markSeq') {
      if (a[key] !== b[key] && [...a.rows, ...b.rows].some(r => r.line && (r.line.seq === a[key] || r.line.seq === b[key]))) return false
    } else if (a[key] !== b[key]) return false
  }
  return true
})

const sameRow = (a, b) => a === b || (a.key === b.key && a.type === b.type && a.line === b.line && a.event === b.event && a.open === b.open && a.long === b.long && a.lines?.length === b.lines?.length)

export default function LogRows({ rows, ...rest }) {
  const chunks = []
  for (let i = 0; i < rows.length; i += CHUNK) {
    const prev = rows[i - 1]
    chunks.push(<Chunk key={i} rows={rows.slice(i, i + CHUNK)} before={prev?.line ? clockOf(prev.line.ms).time : ''} {...rest} />)
  }
  return chunks
}
