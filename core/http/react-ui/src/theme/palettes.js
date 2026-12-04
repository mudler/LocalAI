// The theme files, by palette id. The CSS of the page comes from the same
// files (scripts/gen-theme.mjs); this is for code that has to compute with
// colours, such as the contrast check of an accent.
import localai from './theme-localai.json' with { type: 'json' }
import graphite from './theme-graphite.json' with { type: 'json' }
import paper from './theme-paper.json' with { type: 'json' }
import black from './theme-black.json' with { type: 'json' }
import highContrast from './theme-high-contrast.json' with { type: 'json' }
import terminal from './theme-terminal.json' with { type: 'json' }
import dusk from './theme-dusk.json' with { type: 'json' }
import neon from './theme-neon.json' with { type: 'json' }
import nord from './theme-nord.json' with { type: 'json' }
import dracula from './theme-dracula.json' with { type: 'json' }
import solarized from './theme-solarized.json' with { type: 'json' }
import { DEFAULT_PALETTE } from '../utils/palette.js'

export const THEMES = Object.freeze({
  localai, graphite, paper, black, 'high-contrast': highContrast, terminal, dusk, neon, nord, dracula, solarized,
})

export const themeOf = (id) => THEMES[id] || THEMES[DEFAULT_PALETTE]
