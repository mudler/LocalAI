// A vite server for tests that load a .jsx component: react-i18next answers
// with the key, and stubs replace the modules a test names by import id.
import { createServer } from 'vite'

const I18N = "export const useTranslation = () => ({ t: (k) => k, i18n: { language: 'en' } }); export const Trans = () => null"

export function jsxServer(stubs = {}) {
  const all = { 'react-i18next': I18N, ...stubs }
  return createServer({
    configFile: false,
    logLevel: 'error',
    // A package a test stubs must go through the plugin, not be loaded by node.
    ssr: { noExternal: ['react-i18next', ...Object.keys(stubs).filter(id => !id.startsWith('.'))] },
    server: { middlewareMode: true, hmr: false, ws: false },
    plugins: [{
      name: 'test-stubs',
      enforce: 'pre',
      resolveId(id) { if (id in all) return `\0stub:${id}` },
      load(id) { if (id.startsWith('\0stub:')) return all[id.slice(6)] },
    }],
  })
}
