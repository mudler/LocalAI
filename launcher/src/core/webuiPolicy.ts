// The security policy of the WebUI view, as pure decisions. No Electron import:
// webuiView.ts calls these from the Electron handlers, and the tests call them
// with hostile input under plain Node. The Android client has a Kotlin port
// (WebuiPolicy.kt, OAuthSignInFlow.kt) that must pass the same cases: a change
// here goes with a change there and a new test/fixtures/webui-policy.json.
//
// The WebUI view renders server pages, model output and MCP app frames, so
// everything it asks for is untrusted:
//   - navigation stays on the one server origin the user chose (plus the
//     identity provider origin(s) for the duration of an OAuth/OIDC sign-in
//     started from the server's login route); any other http, https or mailto
//     link opens in the system browser; every other scheme is refused;
//   - no page ever creates a window;
//   - permissions are refused unless the server origin asks for microphone,
//     camera or clipboard write in response to a user action;
//   - downloads always go through the native save dialog with a cleaned name.

// ---- origins ------------------------------------------------------------------

/**
 * The origin of an http or https URL as `scheme://host[:port]`, normalised the
 * way Chromium does it (lower-case host, punycode, default port dropped, IPv6
 * and numeric IPv4 forms canonicalised). undefined for any other scheme, for
 * text that is not a URL, and for a URL with user info: `http://a@b` is a
 * classic look-alike, and the view never needs credentials in a URL.
 */
export function httpOrigin(url: string): string | undefined {
  let u: URL
  try {
    u = new URL(url)
  } catch {
    return undefined
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return undefined
  if (u.username !== '' || u.password !== '') return undefined
  if (u.hostname === '') return undefined
  return u.origin
}

/** True when `url` is an http or https URL on exactly `serverOrigin` (scheme, host and port). */
export function isServerOrigin(url: string, serverOrigin: string): boolean {
  const o = httpOrigin(url)
  return o !== undefined && o === serverOrigin
}

/** Schemes the system browser may be asked to open. */
const EXTERNAL_SCHEMES = new Set(['http:', 'https:', 'mailto:'])

/** The URL to give the system browser, or undefined when it must not leave the app. */
export function externalUrl(url: string): string | undefined {
  let u: URL
  try {
    u = new URL(url)
  } catch {
    return undefined
  }
  if (!EXTERNAL_SCHEMES.has(u.protocol)) return undefined
  if (u.protocol === 'mailto:') return u.href
  if (u.username !== '' || u.password !== '' || u.hostname === '') return undefined
  return u.href
}

// ---- navigation -----------------------------------------------------------------

export type NavigationDecision =
  | { action: 'allow' }
  /** Do not navigate the view; open this URL in the system browser instead. */
  | { action: 'external'; url: string }
  | { action: 'deny'; reason: string }

export interface NavigationContext {
  /** The main frame of the view, or a subframe (iframe) inside it. */
  frame: 'main' | 'sub'
  /**
   * Additional http/https origins temporarily allowed for main-frame
   * navigation (for example, an OAuth/OIDC identity provider during sign-in).
   * Never applies to subframes.
   */
  allowedOrigins?: ReadonlySet<string>
}

/**
 * Decides a navigation the page started (link, form, `location`, redirect).
 * Navigations the launcher starts itself (loadURL) do not come through here.
 */
export function decideNavigation(url: string, serverOrigin: string, ctx: NavigationContext = { frame: 'main' }): NavigationDecision {
  if (isServerOrigin(url, serverOrigin)) return { action: 'allow' }
  let u: URL
  try {
    u = new URL(url)
  } catch {
    return { action: 'deny', reason: 'not a URL' }
  }
  if (ctx.frame === 'sub') {
    // The WebUI draws MCP apps, previews and documents in srcdoc frames, and
    // object URLs it made itself. Nothing else may load inside the view.
    if (u.href === 'about:blank' || u.href === 'about:srcdoc') return { action: 'allow' }
    if (u.protocol === 'blob:' && isServerOrigin(u.pathname, serverOrigin)) return { action: 'allow' }
    // A frame never opens the browser by itself: that would let any embedded
    // page pop browser tabs without a click.
    return { action: 'deny', reason: `subframe to ${u.protocol}` }
  }
  if (u.protocol === 'http:' || u.protocol === 'https:') {
    if (u.username !== '' || u.password !== '') return { action: 'deny', reason: 'credentials in URL' }
    if (ctx.allowedOrigins && ctx.allowedOrigins.size > 0) {
      const origin = httpOrigin(u.href)
      if (origin !== undefined && ctx.allowedOrigins.has(origin)) return { action: 'allow' }
    }
    const ext = externalUrl(u.href)
    return ext ? { action: 'external', url: ext } : { action: 'deny', reason: 'bad http URL' }
  }
  if (u.protocol === 'mailto:') return { action: 'external', url: u.href }
  // javascript:, file:, data:, blob:, about:, chrome:, devtools:, custom protocols.
  return { action: 'deny', reason: `scheme ${u.protocol}` }
}

// ---- OAuth / OIDC sign-in flow --------------------------------------------------

/**
 * Server routes that start an OAuth/OIDC sign-in flow: they set the
 * `oauth_state` cookie on the server origin and redirect to the identity
 * provider (see `core/http/routes/auth.go`).
 */
const OAUTH_LOGIN_PATHS: ReadonlySet<string> = new Set(['/api/auth/oidc/login', '/api/auth/github/login'])

/** How long a navigation to a login route waits for the server's redirect to the IdP. */
export const OAUTH_PENDING_TIMEOUT_MS = 30_000

/** How long an active OAuth/OIDC sign-in flow stays open (matches the server's 10 min `oauth_state` cookie). */
export const OAUTH_SIGNIN_TIMEOUT_MS = 10 * 60 * 1000

/** Maximum distinct cross-origin IdP hosts allowed in a single federated sign-in chain. */
export const OAUTH_MAX_ORIGINS = 5

/** True when `url` is a LocalAI OAuth/OIDC login initiation route on `serverOrigin`. */
export function isOAuthLoginUrl(url: string, serverOrigin: string): boolean {
  if (!isServerOrigin(url, serverOrigin)) return false
  return OAUTH_LOGIN_PATHS.has(new URL(url).pathname)
}

type OAuthFlowState =
  | { phase: 'idle' }
  | { phase: 'pending'; expiresAt: number }
  | { phase: 'active'; origins: ReadonlySet<string>; expiresAt: number }

/**
 * Tracks a single OAuth/OIDC sign-in flow for one WebUI view.
 *
 * The server's `/api/auth/oidc/login` and `/api/auth/github/login` routes set
 * an `HttpOnly` `oauth_state` cookie in the view's session and redirect to the
 * identity provider. Allowing main-frame navigation to the provider origin(s)
 * only for the duration of that sign-in keeps the state cookie and resulting
 * session cookie in the launcher's partition while keeping every other policy
 * boundary intact (subframes, permissions, downloads, windows, non-http
 * schemes, and cross-origin links outside the flow).
 */
export class OAuthSignInFlow {
  private state: OAuthFlowState = { phase: 'idle' }

  constructor(private readonly serverOrigin: string) {}

  get phase(): OAuthFlowState['phase'] {
    return this.state.phase
  }

  /** Resets the flow immediately (view closed, server switched, or launcher-initiated navigation). */
  reset(): void {
    this.state = { phase: 'idle' }
  }

  private expire(nowMs: number): void {
    if (this.state.phase !== 'idle' && nowMs > this.state.expiresAt) {
      this.state = { phase: 'idle' }
    }
  }

  /** Decides a `will-frame-navigate` event and updates the flow state. */
  onNavigate(url: string, frame: NavigationContext['frame'], nowMs: number): NavigationDecision {
    this.expire(nowMs)
    if (frame === 'sub') return decideNavigation(url, this.serverOrigin, { frame: 'sub' })
    if (isOAuthLoginUrl(url, this.serverOrigin)) {
      this.state = { phase: 'pending', expiresAt: nowMs + OAUTH_PENDING_TIMEOUT_MS }
      return { action: 'allow' }
    }
    if (isServerOrigin(url, this.serverOrigin)) {
      this.state = { phase: 'idle' }
      return { action: 'allow' }
    }
    if (this.state.phase === 'active') {
      return decideNavigation(url, this.serverOrigin, { frame: 'main', allowedOrigins: this.state.origins })
    }
    // A cross-origin navigation while awaiting a login redirect cancels the pending state.
    if (this.state.phase === 'pending') this.state = { phase: 'idle' }
    return decideNavigation(url, this.serverOrigin, { frame: 'main' })
  }

  /** Decides a `will-redirect` event and updates the flow state. */
  onRedirect(url: string, frame: NavigationContext['frame'], nowMs: number): NavigationDecision {
    this.expire(nowMs)
    if (frame === 'sub') return decideNavigation(url, this.serverOrigin, { frame: 'sub' })
    if (isOAuthLoginUrl(url, this.serverOrigin)) {
      this.state = { phase: 'pending', expiresAt: nowMs + OAUTH_PENDING_TIMEOUT_MS }
      return { action: 'allow' }
    }
    if (isServerOrigin(url, this.serverOrigin)) {
      this.state = { phase: 'idle' }
      return { action: 'allow' }
    }
    const targetOrigin = httpOrigin(url)
    if (targetOrigin !== undefined) {
      if (this.state.phase === 'pending') {
        this.state = { phase: 'active', origins: new Set([targetOrigin]), expiresAt: nowMs + OAUTH_SIGNIN_TIMEOUT_MS }
        return { action: 'allow' }
      }
      if (this.state.phase === 'active') {
        if (this.state.origins.has(targetOrigin)) return { action: 'allow' }
        if (this.state.origins.size < OAUTH_MAX_ORIGINS) {
          const origins = new Set(this.state.origins)
          origins.add(targetOrigin)
          this.state = { ...this.state, origins }
          return { action: 'allow' }
        }
      }
    } else if (this.state.phase === 'pending') {
      this.state = { phase: 'idle' }
    }
    const allowedOrigins = this.state.phase === 'active' ? this.state.origins : undefined
    return decideNavigation(url, this.serverOrigin, { frame: 'main', allowedOrigins })
  }

  /** Decides a `webRequest.onBeforeRequest` mainFrame/subFrame check without expanding allowed origins. */
  onBeforeRequest(url: string, frame: NavigationContext['frame'], nowMs: number): NavigationDecision {
    this.expire(nowMs)
    if (frame === 'sub') return decideNavigation(url, this.serverOrigin, { frame: 'sub' })
    const allowedOrigins = this.state.phase === 'active' ? this.state.origins : undefined
    return decideNavigation(url, this.serverOrigin, { frame: 'main', allowedOrigins })
  }

  /** Called on `did-finish-load` for the view's current URL. */
  onLoad(currentUrl: string, nowMs: number): void {
    this.expire(nowMs)
    if (this.state.phase === 'pending') {
      // The login route rendered a page (for example an error) without redirecting to an IdP.
      this.state = { phase: 'idle' }
    } else if (this.state.phase === 'active' && isServerOrigin(currentUrl, this.serverOrigin)) {
      this.state = { phase: 'idle' }
    }
  }

  /** Called on main-frame `did-fail-load` (excluding ERR_ABORTED). */
  onLoadFailed(nowMs: number): void {
    this.expire(nowMs)
    if (this.state.phase === 'pending') this.state = { phase: 'idle' }
  }
}

// ---- add-on OAuth in the system browser -------------------------------------------

/**
 * The login of an add-on or connector is bound to the browser that started it:
 * the server sets a nonce cookie on `POST .../oauth/start`, and the callback
 * needs it back. If the view started the login and the system browser got the
 * authorize URL, the callback would arrive without the cookie
 * (`oauth=error&class=invalid_state`). So when a page of the server leaves for
 * an authorization request on another origin, the whole login is moved: the
 * system browser opens that same page, and the person presses Connect there, so
 * the cookie, the callback and the session all live in that one browser. Google
 * and others also refuse OAuth in embedded views, so it is never run in the
 * view. Any page qualifies: add-on pages start this login too (see
 * `useOAuthConnections.js`).
 *
 * The caller asks only about main-frame navigations that the normal rules send
 * to the system browser, so the server sign-in (OAuthSignInFlow) is unaffected.
 *
 * Returns the URL for the system browser, or undefined when this navigation is
 * not that (the view is not on the server, or the target is not an
 * authorization request). The path is kept as it is, with any prefix the server
 * is behind; the query and fragment are dropped.
 */
export function oauthBrowserHandoff(targetUrl: string, currentUrl: string | undefined, serverOrigin: string): string | undefined {
  if (currentUrl === undefined || !isServerOrigin(currentUrl, serverOrigin)) return undefined
  if (httpOrigin(targetUrl) === undefined || isServerOrigin(targetUrl, serverOrigin)) return undefined
  // Only an authorization request (it always carries state and redirect_uri),
  // not an ordinary link to a documentation page.
  const q = new URL(targetUrl).searchParams
  if (!q.has('state') || !q.has('redirect_uri')) return undefined
  return `${serverOrigin}${new URL(currentUrl).pathname}`
}

// ---- new windows ----------------------------------------------------------------

export type WindowOpenDecision =
  /** Load this URL in the WebUI view itself (same origin, WebUI page). */
  | { route: 'same-view'; url: string }
  | { route: 'external'; url: string }
  | { route: 'none'; reason: string }

/**
 * The same-origin paths that `window.open` or `target=_blank` may load in the
 * view itself: the single-page WebUI. Anything else on the server origin (the
 * API, the swagger page, sign-in routes that hand over to an identity
 * provider) opens in the system browser, where a new tab is what the page meant.
 */
export function sameViewPath(pathname: string): boolean {
  return pathname === '/app' || pathname.startsWith('/app/')
}

/**
 * Decides `window.open`, `target=_blank` and similar. The answer never creates
 * a window: Electron is always told to deny, and the caller routes the URL.
 */
export function decideWindowOpen(url: string, serverOrigin: string): WindowOpenDecision {
  if (isServerOrigin(url, serverOrigin)) {
    const u = new URL(url)
    if (sameViewPath(u.pathname)) return { route: 'same-view', url: u.href }
    return { route: 'external', url: u.href }
  }
  const nav = decideNavigation(url, serverOrigin, { frame: 'main' })
  if (nav.action === 'external') return { route: 'external', url: nav.url }
  return { route: 'none', reason: nav.action === 'deny' ? nav.reason : 'refused' }
}

// ---- permissions ----------------------------------------------------------------

/** Permissions the server origin may get at all. Everything else is refused. */
export type GrantablePermission = 'media' | 'clipboard-sanitized-write'

/** Permissions whose choice the user makes once per origin and the launcher remembers. */
export type RememberedPermission = 'media'

export type PermissionChoice = 'allow' | 'deny'

/** Remembered choices, per origin. Plain data so it can live in launcher.json. */
export interface PermissionStore {
  [origin: string]: Partial<Record<RememberedPermission, PermissionChoice>>
}

export const emptyPermissionStore = (): PermissionStore => ({})

export function recall(store: PermissionStore, origin: string, permission: RememberedPermission): PermissionChoice | undefined {
  return Object.prototype.hasOwnProperty.call(store, origin) ? store[origin][permission] : undefined
}

export function remember(store: PermissionStore, origin: string, permission: RememberedPermission, choice: PermissionChoice): PermissionStore {
  const prev = Object.prototype.hasOwnProperty.call(store, origin) ? store[origin] : {}
  return { ...store, [origin]: { ...prev, [permission]: choice } }
}

/** Forgets every choice, or the choices of one origin. */
export function resetPermissions(store: PermissionStore, origin?: string): PermissionStore {
  if (origin === undefined) return {}
  const out: PermissionStore = {}
  for (const [o, v] of Object.entries(store)) if (o !== origin) out[o] = v
  return out
}

/** Reads a store from the config file. Anything malformed is dropped, never trusted. */
export function parsePermissionStore(v: unknown): PermissionStore {
  const out: PermissionStore = {}
  if (typeof v !== 'object' || v === null || Array.isArray(v)) return out
  for (const [origin, choices] of Object.entries(v as Record<string, unknown>)) {
    if (httpOrigin(origin) !== origin) continue
    if (typeof choices !== 'object' || choices === null || Array.isArray(choices)) continue
    const media = (choices as Record<string, unknown>).media
    if (media === 'allow' || media === 'deny') out[origin] = { media }
  }
  return out
}

export interface PermissionRequestInfo {
  permission: string
  /** The URL of the frame that asks (Electron's `requestingUrl`, or the check's origin). */
  requestingUrl: string
  /** The URL of the top-level page of the view. */
  topUrl: string
  /** The kinds of media for a `media` request; empty means unknown. */
  mediaTypes?: readonly string[]
  /** The page had a user action shortly before (see hasRecentGesture). */
  userGesture: boolean
}

/**
 * `ask` means: show the user a prompt, then remember the answer if they want.
 * The caller treats any value it does not know as `deny`.
 */
export type PermissionDecision = 'allow' | 'deny' | 'ask'

/** Decides a permission request (the page called getUserMedia, clipboard.writeText, ...). */
export function decidePermission(r: PermissionRequestInfo, serverOrigin: string, store: PermissionStore): PermissionDecision {
  // Both the asking frame and the page around it must be the server: an
  // iframe of another origin inside a server page gets nothing.
  if (!isServerOrigin(r.requestingUrl, serverOrigin) || !isServerOrigin(r.topUrl, serverOrigin)) return 'deny'
  if (r.permission === 'clipboard-sanitized-write') return r.userGesture ? 'allow' : 'deny'
  if (r.permission === 'media') {
    const types = r.mediaTypes ?? []
    if (types.some((t) => t !== 'audio' && t !== 'video')) return 'deny'
    if (!r.userGesture) return 'deny'
    const remembered = recall(store, serverOrigin, 'media')
    return remembered ?? 'ask'
  }
  return 'deny'
}

/**
 * Decides a synchronous permission check (navigator.permissions.query, the
 * checks Chromium makes before a request). It never asks: only a remembered
 * allow or the clipboard write of the server origin pass.
 */
export function decidePermissionCheck(
  permission: string,
  requestingOrigin: string,
  topUrl: string,
  serverOrigin: string,
  store: PermissionStore,
): boolean {
  if (httpOrigin(requestingOrigin) !== serverOrigin || !isServerOrigin(topUrl, serverOrigin)) return false
  if (permission === 'clipboard-sanitized-write') return true
  if (permission === 'media') return recall(store, serverOrigin, 'media') === 'allow'
  return false
}

/**
 * Chromium's transient user activation lasts about five seconds after a
 * click or a key press. The main process cannot read it, so it keeps the
 * time of the last input event it saw for the view and uses the same window.
 */
export const GESTURE_WINDOW_MS = 5000

export function hasRecentGesture(lastInputMs: number | undefined, nowMs: number, windowMs = GESTURE_WINDOW_MS): boolean {
  return lastInputMs !== undefined && nowMs >= lastInputMs && nowMs - lastInputMs <= windowMs
}

/** Input event types (Electron's InputEvent.type) that count as a user action. */
export const GESTURE_INPUT_TYPES: ReadonlySet<string> = new Set(['mouseDown', 'mouseUp', 'keyDown', 'rawKeyDown', 'touchStart', 'touchEnd'])

// ---- downloads ------------------------------------------------------------------

const MAX_FILE_NAME = 120
const WINDOWS_RESERVED = /^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$/i

/**
 * The file name to suggest in the save dialog. The page chooses the suggested
 * name, so it is cleaned: no folders, no control or direction-override
 * characters (which can hide the real extension), no leading dots (hidden
 * files), no trailing dots or spaces, no reserved Windows names.
 */
export function sanitizeFileName(name: string, fallback = 'download'): string {
  let s = String(name)
  // Keep only the last path part, whatever separator the page used.
  s = s.split(/[/\\]/).pop() ?? ''
  // Control characters, bidirectional overrides and isolates, zero-width characters.
  s = s.replace(/[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u202a-\u202e\u2066-\u2069\ufeff]/g, '')
  // Characters that are not allowed in file names on some platform.
  s = s.replace(/[<>:"|?*]/g, '_')
  s = s.replace(/^[.\s]+/, '').replace(/[.\s]+$/, '')
  if (WINDOWS_RESERVED.test(s)) s = `_${s}`
  if (s.length > MAX_FILE_NAME) {
    const dot = s.lastIndexOf('.')
    const ext = dot > 0 && s.length - dot <= 16 ? s.slice(dot) : ''
    s = s.slice(0, MAX_FILE_NAME - ext.length) + ext
  }
  return s === '' ? fallback : s
}

// ---- remote servers -------------------------------------------------------------

export type RemoteOriginResult =
  | { ok: true; origin: string; host: string }
  | { ok: false; reason: 'invalid-url' | 'scheme' | 'credentials' | 'needs-https' }

function ipv4(host: string): number[] | undefined {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host)
  if (!m) return undefined
  const parts = m.slice(1).map(Number)
  return parts.every((p) => p <= 255) ? parts : undefined
}

/**
 * True for a host that is this computer or a private network address, written
 * as an IP literal (or `localhost`). Host names other than `localhost` are not
 * trusted here, because a name can resolve to anything: they need https.
 */
export function isLocalOrPrivateHost(hostname: string): boolean {
  const h = hostname.toLowerCase()
  if (h === 'localhost') return true
  const v4 = ipv4(h)
  if (v4) {
    const [a, b] = v4
    return (
      a === 127 || // loopback
      a === 10 ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 192 && b === 168) ||
      (a === 169 && b === 254) || // link-local
      (a === 100 && b >= 64 && b <= 127) // shared address space, used by mesh VPNs
    )
  }
  if (h.startsWith('[') && h.endsWith(']')) {
    const v6 = h.slice(1, -1)
    if (v6 === '::1') return true
    if (/^f[cd][0-9a-f]{0,2}:/.test(v6)) return true // fc00::/7 unique local
    if (/^fe[89ab][0-9a-f]?:/.test(v6)) return true // fe80::/10 link-local
    return false
  }
  return false
}

/**
 * Checks a server address the user typed. Only the origin is kept (the view
 * always opens `/app` on it). Plain http is accepted for any host (owner
 * decision 2026-11-15: it works out of the box); the shell shows a warning and
 * a chip for http off this computer (`isInsecureRemote` in testConnection.ts).
 */
export function validateRemoteOrigin(input: string): RemoteOriginResult {
  const text = input.trim()
  if (text === '' || text.length > 2048) return { ok: false, reason: 'invalid-url' }
  let u: URL
  try {
    u = new URL(text)
  } catch {
    return { ok: false, reason: 'invalid-url' }
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return { ok: false, reason: 'scheme' }
  if (u.username !== '' || u.password !== '') return { ok: false, reason: 'credentials' }
  if (u.hostname === '') return { ok: false, reason: 'invalid-url' }
  return { ok: true, origin: u.origin, host: u.host }
}
