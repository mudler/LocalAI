// The geometry of a Sparkline, apart from React so it can be tested alone.
// `points` are numbers and nulls (and anything else counts as null), one for
// each time slot, so the place of a point is its time. Returns
// null with fewer than two numbers. A run of two or more numbers is a line with
// a soft area under it; a lone number between gaps is a dot.

const WIDTH = 100
const HEIGHT = 24
const PAD = 2

export function sparklineGeometry(points) {
  const values = (Array.isArray(points) ? points : []).map(value => (typeof value === 'number' && Number.isFinite(value) ? value : null))
  const numbers = values.filter(value => value !== null)
  if (numbers.length < 2) return null
  const max = Math.max(...numbers)
  const min = Math.min(...numbers)
  const range = max - min || 1
  const step = values.length > 1 ? (WIDTH - 2 * PAD) / (values.length - 1) : 0
  const at = (value, index) => ({
    x: Math.round((PAD + index * step) * 100) / 100,
    // A flat series sits in the middle.
    y: Math.round((max === min ? HEIGHT / 2 : HEIGHT - PAD - ((value - min) / range) * (HEIGHT - 2 * PAD)) * 100) / 100,
  })
  const runs = []
  let run = []
  values.forEach((value, index) => {
    if (value === null) { if (run.length) runs.push(run); run = [] } else run.push(at(value, index))
  })
  if (run.length) runs.push(run)
  const lines = []
  const areas = []
  const dots = []
  for (const part of runs) {
    if (part.length === 1) { dots.push(part[0]); continue }
    const d = part.map((p, i) => `${i ? 'L' : 'M'}${p.x} ${p.y}`).join(' ')
    lines.push(d)
    areas.push(`${d} L${part[part.length - 1].x} ${HEIGHT} L${part[0].x} ${HEIGHT} Z`)
  }
  return { width: WIDTH, height: HEIGHT, lines, areas, dots }
}
