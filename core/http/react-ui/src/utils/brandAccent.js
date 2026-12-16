// Turns the accent colours of GET /api/branding into the kit's accent roles.
// A brand colour is taken as it is when text stays readable with it, and is
// otherwise darkened (light mode) or lightened (dark mode) just enough: every
// role keeps 4.5:1 where the interface draws it.

const COLOUR = /^#[0-9a-fA-F]{6}$/
const MINIMUM = 4.5

const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16))
const hex = (c) => `#${c.map((v) => Math.round(v).toString(16).padStart(2, '0')).join('')}`
const mix = (a, b, share) => rgb(hex(a.map((v, i) => v * (1 - share) + b[i] * share)))
const luminance = (c) => {
  const [r, g, b] = c.map((v) => v / 255).map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

// colour must be #rrggbb; palette is the theme's role map of the mode.
export function accentRoles(colour, mode, palette) {
  const surfaces = ['canvas', 'inset', 'card', 'hover'].map((k) => rgb(palette[k]))
  const towards = mode === 'light' ? [0, 0, 0] : [255, 255, 255]
  const washShare = mode === 'light' ? 0.14 : 0.18
  let accent = rgb(colour)
  let wash
  // Ends at black or white at the latest, which both clear every surface.
  for (let share = 0; share <= 1; share += 0.02) {
    accent = mix(rgb(colour), towards, share)
    wash = mix(rgb(palette.card), accent, washShare)
    if ([...surfaces, wash].every((s) => contrast(accent, s) >= MINIMUM)) break
  }
  const onAccent = [[255, 255, 255], [0, 0, 0]]
    .sort((a, b) => contrast(b, accent) - contrast(a, accent))[0]
  return { accent: hex(accent), 'on-accent': hex(onAccent), 'accent-text': hex(accent), 'accent-wash': hex(wash) }
}

// The style sheet that puts the accents over the theme; "" when neither
// colour is one. Nothing else of the branding reaches CSS. `theme` is the
// LocalAI theme; `palettes` the other theme files by id, so the accent is
// adjusted against the surfaces of each and applies on all of them.
export function brandAccentCss(light, dark, theme, palettes = {}) {
  const targets = [['', theme], ...Object.entries(palettes).map(([id, file]) => [`[data-palette="${id}"]`, file])]
  return targets.flatMap(([selector, file]) => [['light', light], ['dark', dark]]
    .filter(([, colour]) => typeof colour === 'string' && COLOUR.test(colour))
    .map(([mode, colour]) => {
      const roles = Object.entries(accentRoles(colour, mode, file[mode]))
        .map(([role, value]) => `--dk-${role}: ${value};`).join(' ')
      return `:root${selector}[data-theme="${mode}"] { ${roles} }`
    }))
    .join('\n')
}
