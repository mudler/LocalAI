// Where the data of a chat can go, as GET /api/chats/{id}/reach says it: a
// level and the facts behind it. The server decides the level; this file only
// turns its answer into words and marks for the privacy shield of the chat
// footer. The rules are in core/services/studio/datareach.
//
// level   local   the model runs on this server and nothing on in the chat
//                 sends data outside
//         tools   the model runs here, but some tools send data outside
//         remote  the model, or a model it can hand the request to, is
//                 served outside this server, or where it runs is not known
//         unknown the page has no answer (the request failed). It has its
//                 own question mark, in neutral grey with a dashed outline:
//                 nothing unknown is shown as local.

export const REACH_LEVELS = ['local', 'tools', 'remote', 'unknown']

// The shape inside the shield, so the level does not rest on colour alone:
// a tick, an exclamation mark, an arrow going out (the data leaves) and a
// question mark (not known).
export const LEVEL_GLYPH = { local: 'tick', tools: 'bang', remote: 'out', unknown: 'question' }

// The tone each level is drawn in: the kit's ok, warn and error, and muted
// (neutral grey) for a level the page does not know: it is not a warning, it
// is the lack of an answer.
export const LEVEL_TONE = { local: 'ok', tools: 'warn', remote: 'error', unknown: 'muted' }

// levelOf reads the level of an answer; anything the page does not know is
// unknown.
export function levelOf(reach) {
  const l = reach?.level
  return l === 'local' || l === 'tools' || l === 'remote' ? l : 'unknown'
}

// The mark of one reason row: ok (a tick), out (a tool sends data out, or
// may) or warn (the model is outside this server, or where it runs is not
// known). The mark follows the level of the reason, so a row is never louder
// than the level it gives.
export function reasonMark(r) {
  if (r?.level === 'local') return 'ok'
  if (r?.level === 'tools') return 'out'
  return 'warn'
}

// The step of a model chain, as words, for a model that is not the chat's own.
const VIA = ['alias', 'vision_alias', 'failover', 'router', 'router_fallback', 'router_classifier', 'pipeline']

// The name of a model with the step that reached it: "gpt-4o (failover target)".
function modelName(r, t) {
  const name = r.subject || t('privacy.reason.noModel')
  return r.via && VIA.includes(r.via) ? t('privacy.via', { model: name, via: t(`privacy.viaKind.${r.via}`) }) : name
}

// backendWords: the backend of a model, or the sentence for a backend that is
// detected when the model loads.
const backendWords = (r, t) => r.detail || t('privacy.reason.autoBackend')

// reasonView turns one reason of the server into a row of the panel:
// { key, mark, title, detail, action }. action is null or
// { kind: 'model' | 'builtin' | 'mcp' | 'link', label, group?, mcpKey?, to? };
// the page decides what each kind does. t is the translation function of the
// chat namespace.
export function reasonView(r, t, options = {}) {
  const view = viewOf(r, t, options)
  // A switch that the chat cannot change (a project or an agent holds it)
  // gets no action.
  return r?.locked && (view.action?.kind === 'builtin' || view.action?.kind === 'mcp') ? { ...view, action: null } : view
}

function viewOf(r, t, { isAdmin = false } = {}) {
  const code = r?.code || ''
  const mark = reasonMark(r)
  const key = `${code}:${r?.subject || ''}:${r?.via || ''}:${r?.group || ''}`
  const changeModel = { kind: 'model', label: t('privacy.action.changeModel') }
  const turnOff = (group) => ({ kind: 'builtin', group, label: t('privacy.action.turnOff') })
  switch (code) {
    case 'model_local':
      return {
        key, mark, title: t('privacy.reason.modelLocal'),
        detail: [r.subject, backendWords(r, t), r.count > 1 ? t('privacy.reason.chainLocal', { count: r.count }) : ''].filter(Boolean).join(' · '),
        action: null,
      }
    case 'model_proxy':
      return {
        key, mark, title: r.via ? t('privacy.reason.modelProxyVia') : t('privacy.reason.modelProxy'),
        detail: r.upstream
          ? t('privacy.reason.proxyTo', { model: modelName(r, t), backend: r.detail, host: r.upstream })
          : [modelName(r, t), r.detail].filter(Boolean).join(' · '),
        action: changeModel,
      }
    case 'model_external':
      return { key, mark, title: t('privacy.reason.modelExternal'), detail: t('privacy.reason.externalDetail', { model: modelName(r, t), backend: r.detail }), action: changeModel }
    case 'model_unknown':
      return { key, mark, title: t('privacy.reason.modelUnknown'), detail: r.subject ? t('privacy.reason.unknownDetail', { model: modelName(r, t) }) : t('privacy.reason.noModel'), action: changeModel }
    case 'model_too_deep':
      return { key, mark, title: t('privacy.reason.modelTooDeep'), detail: t('privacy.reason.tooDeepDetail', { model: modelName(r, t) }), action: changeModel }
    case 'model_tools':
      return { key, mark, title: t('privacy.reason.modelTools'), detail: t('privacy.reason.modelToolsDetail', { model: modelName(r, t) }), action: null }
    case 'web':
      return {
        key, mark, title: t('privacy.reason.web'),
        detail: r.detail && r.detail !== 'builtin' && r.detail !== 'mixed' ? t('privacy.reason.webAddon', { addon: r.detail }) : t('privacy.reason.webDetail'),
        action: turnOff('web'),
      }
    case 'shell_host':
      return { key, mark, title: t('privacy.reason.shellHost'), detail: t('privacy.reason.shellHostDetail'), action: null }
    case 'shell_network':
      return { key, mark, title: t('privacy.reason.shellNetwork'), detail: r.detail === 'all' ? t('privacy.reason.shellNetworkAll') : t('privacy.reason.shellNetworkRegistries'), action: null }
    case 'shell_rules':
      return { key, mark, title: t('privacy.reason.shellRules'), detail: t('privacy.reason.shellRulesDetail', { count: r.count || 0 }), action: null }
    case 'shell_unenforced':
      return { key, mark, title: t('privacy.reason.shellUnenforced'), detail: t('privacy.reason.shellUnenforcedDetail'), action: null }
    case 'shell_offline':
      return { key, mark, title: t('privacy.reason.shellOffline'), detail: t('privacy.reason.shellOfflineDetail'), action: null }
    case 'addon':
      return {
        key, mark, title: t('privacy.reason.addon', { addon: r.title || r.subject }),
        detail: r.count > 0 ? t('privacy.reason.addonConnections', { count: r.count }) : t('privacy.reason.addonDetail'),
        action: r.subject ? { kind: 'link', to: `/app/addons/${encodeURIComponent(r.subject)}`, label: t('privacy.action.manage') } : null,
      }
    case 'mcp_server':
      return { key, mark, title: t('privacy.reason.mcpServer', { name: r.subject }), detail: t('privacy.reason.mcpDetail'), action: { kind: 'mcp', mcpKey: r.subject, label: t('privacy.action.turnOff') } }
    case 'mcp_connector':
      return { key, mark, title: t('privacy.reason.mcpConnector', { name: r.title || r.subject }), detail: t('privacy.reason.mcpDetail'), action: r.subject ? { kind: 'mcp', mcpKey: `connector:${r.subject}`, label: t('privacy.action.turnOff') } : null }
    case 'helper_model':
      return {
        key, mark, title: r.group === 'collections' ? t('privacy.reason.helperCollections') : t('privacy.reason.helperMedia'),
        detail: r.unknown && !r.detail ? t('privacy.reason.unknownDetail', { model: r.subject }) : [r.subject, r.detail].filter(Boolean).join(' · '),
        action: isAdmin ? { kind: 'link', to: '/app/settings', label: t('privacy.action.settings') } : null,
      }
    case 'client_tools':
      return { key, mark, title: t('privacy.reason.clientTools'), detail: t('privacy.reason.clientToolsDetail', { count: r.count || 0 }), action: turnOff('localai_client') }
    case 'saved_agents':
      return { key, mark, title: t('privacy.reason.savedAgents'), detail: t('privacy.reason.savedAgentsDetail'), action: turnOff('saved_agents') }
    case 'admin_tools':
      return { key, mark, title: t('privacy.reason.adminTools'), detail: t('privacy.reason.adminToolsDetail'), action: turnOff('localai_admin') }
    case 'unknown_group':
      return { key, mark, title: t('privacy.reason.unknownGroup', { group: r.subject }), detail: t('privacy.reason.unknownGroupDetail'), action: null }
    case 'no_tools':
      return { key, mark, title: t('privacy.reason.noTools'), detail: t('privacy.reason.noToolsDetail'), action: null }
    default:
      // A code this page does not know yet: say what the server said, and
      // never show it as fine.
      return { key, mark: mark === 'ok' ? 'out' : mark, title: t('privacy.reason.other'), detail: [r?.subject, r?.detail].filter(Boolean).join(' · '), action: null }
  }
}

// reachKey is what the reach of a chat depends on, as the page knows it: the
// chat, its model, the switches of its tools and its network. The level is
// read again when it changes.
export function reachKey({ chatId = '', model = '', agentId = '', builtins = [], addons = [], mcpOff = [], egress = null } = {}) {
  return JSON.stringify([
    chatId, model, agentId,
    builtins.map((b) => [b.group, !!b.off, b.usable !== false, b.provider || '']),
    addons.map((a) => [a.id, !!a.off, (a.enabled_connections || []).length]),
    [...mcpOff].sort(),
    egress ? [egress.effective || '', !!egress.applies, (egress.rules || []).filter((x) => x.allow).length] : null,
  ])
}
