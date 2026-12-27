import i18n from 'i18next'
import HttpBackend from 'i18next-http-backend'
import LanguageDetector from 'i18next-browser-languagedetector'
import { initReactI18next } from 'react-i18next'
import { apiUrl } from '../utils/basePath'
import { setRequestLanguage } from '../utils/requestLanguage'

export const SUPPORTED_LANGUAGES = [
  { code: 'en', name: 'English', flag: 'EN' },
  { code: 'it', name: 'Italiano', flag: 'IT' },
  { code: 'es', name: 'Español', flag: 'ES' },
  { code: 'de', name: 'Deutsch', flag: 'DE' },
  { code: 'zh-CN', name: '简体中文', flag: 'ZH' },
  { code: 'id', name: 'Bahasa Indonesia', flag: 'ID' },
  { code: 'ko', name: '한국어', flag: 'KO' },
  { code: 'pt-BR', name: 'Português (Brasil)', flag: 'BR' },
  { code: 'fr', name: 'Français', flag: 'FR' },
  { code: 'bn', name: 'বাংলা', flag: 'BN' },
  { code: 'tr', name: 'Türkçe', flag: 'TR' },
]

export const NAMESPACES = [
  'common',
  'nav',
  'errors',
  'auth',
  'home',
  'chat',
  'chats',
  'agents',
  'projects',
  'skills',
  'workspace',
  'pages',
  'models',
  'remotes',
  'p2p',
  'collections',
  'library',
  'media',
  'tools',
  'admin',
  'operate',
  'swarm',
  'cluster',
  'p2psettings',
  'traffic',
  'usage',
  'addons',
  'upgrade',
  'updates',
  'changes',
  'viewas',
]

i18n
  .use(HttpBackend)
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    fallbackLng: 'en',
    supportedLngs: SUPPORTED_LANGUAGES.map((l) => l.code),
    ns: ['common', 'nav', 'errors'],
    defaultNS: 'common',
    debug: import.meta.env.DEV,
    // Sentences that name the product take {{appName}}; setAppName follows
    // the branding. Interpolated values are not parsed again, so a name cannot
    // pull in another string.
    interpolation: { escapeValue: false, defaultVariables: { appName: 'LocalAI' } },
    backend: {
      loadPath: apiUrl('/locales/{{lng}}/{{ns}}.json'),
    },
    detection: {
      order: ['querystring', 'localStorage', 'navigator', 'htmlTag'],
      // i18next checks every exact match before trying base languages.
      // Otherwise the page's lang="en" takes precedence over e.g. it-IT.
      convertDetectedLanguage(code) {
        const base = code.split('-')[0].toLowerCase()
        return SUPPORTED_LANGUAGES.some((l) => l.code === base) ? base : code
      },
      lookupQuerystring: 'lng',
      lookupLocalStorage: 'localai-language',
      caches: [],
    },
    react: {
      useSuspense: true,
    },
  })

i18n.on('languageChanged', (lng) => {
  document.documentElement.setAttribute('lang', lng)
  // The server writes the notes an add-on tool gets in this language.
  setRequestLanguage(lng)
})

export function setAppName(name) {
  const variables = i18n.options.interpolation.defaultVariables
  if (variables.appName === name) return
  variables.appName = name
  // What is on screen was translated with the old name.
  i18n.emit('languageChanged', i18n.language)
}

export default i18n
