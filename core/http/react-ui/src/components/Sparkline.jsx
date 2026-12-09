import { sparklineGeometry } from '../utils/sparkline'
import './sparkline.css'

// A small line of recent values: SVG, no chart library, one accent colour. The
// drawing is decoration (aria-hidden); `label` is the text alternative and is
// read from a visually hidden span, so the value beside it carries the meaning.
// `points` are numbers and nulls: a null breaks the line, so a gap is a gap and
// never a zero. With fewer than two numbers there is nothing to draw and the
// component renders nothing.
export default function Sparkline({ points, label, className = '' }) {
  const geometry = sparklineGeometry(points)
  if (!geometry) return null
  return (
    <span className={`spark ${className}`.trim()} data-testid="sparkline">
      <svg className="spark__svg" viewBox={`0 0 ${geometry.width} ${geometry.height}`} preserveAspectRatio="none" aria-hidden="true" focusable="false">
        {geometry.areas.map(d => <path key={d} className="spark__area" d={d} />)}
        {geometry.lines.map(d => <path key={d} className="spark__line" d={d} vectorEffect="non-scaling-stroke" />)}
        {geometry.dots.map(dot => <circle key={`${dot.x}`} className="spark__dot" cx={dot.x} cy={dot.y} r="1.6" />)}
      </svg>
      {label && <span className="dk-sr-only">{label}</span>}
    </span>
  )
}
