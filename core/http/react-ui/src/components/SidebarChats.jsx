/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { NavLink, useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Icon from './Icon'
import HomeUndoToast from './home/HomeUndoToast'
import { Button } from './ui'
import { announceChatDeleted, CHAT_UNDO_MS, useChatDelete, useChatDeleted } from '../hooks/useChatDelete'
import { useAutomatedChats, useRecentChats } from '../hooks/useRecentChats'
import { useProjectList } from '../hooks/useProjectList'
import { groupRecentChats } from '../utils/groupRecentChats'
import { attention } from '../utils/originChats'
import { chatsApi } from '../utils/api'
import { isIncognitoChat } from '../utils/incognito'
import { allChatsDestination } from '../utils/navigationModel'
import { parseSidebarChatPins, sidebarChatPinsKey } from '../utils/sidebarState'
import { onStored, readStored, writeStored } from '../utils/storage'
import { preloadRoute } from '../router'
import { useUiString } from './wellknown/Identity'

// How many chats the sidebar lists. All chats has the rest.
export const RECENT_CHATS = 8

// The chats part of the sidebar, under the primary items: "Recent", the newest
// chats, and All chats. Chats is not a destination of its own: Home starts a
// chat, and the plus at the right of the heading does the same (New chat); a
// row opens its transcript, All chats keeps the history.
//
// In the collapsed rail the titles do not fit, so only the All chats icon
// stays (sidebar.css); the phone drawer shows the whole list.
export default function SidebarChats({ onClose, collapsed, newChatLabel, addToast, userId }) {
  const { t } = useTranslation(['nav', 'projects', 'chat', 'chats'])
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const pinKey = sidebarChatPinsKey(userId)
  const [pins, setPins] = useState(() => parseSidebarChatPins(readStored(pinKey)))
  const currentPins = useRef(pins)
  const restorePinFocus = useRef(null)
  useEffect(() => onStored(pinKey, (value) => {
    currentPins.current = parseSidebarChatPins(value)
    setPins(currentPins.current)
  }), [pinKey])
  const savePins = (next) => {
    currentPins.current = next
    setPins(next)
    writeStored(pinKey, JSON.stringify(next))
  }
  useChatDeleted((id) => {
    if (currentPins.current.includes(id)) savePins(currentPins.current.filter(pin => pin !== id))
  })
  const { pinned, recent } = useRecentChats(true, RECENT_CHATS, pathname, pins)
  const { pending, request, undo, commit } = useChatDelete({
    remove: async (id) => {
      await chatsApi.delete(id)
      announceChatDeleted(id)
    },
    onFailed: (error) => addToast(error.message || t('chats:errors.delete'), 'error'),
  })
  const { projects } = useProjectList(recent.some(c => c.projectId))
  const groups = groupRecentChats(recent, projects)
  // The chats that no person started are not listed here (All chats has them
  // on a tab of their own); the entry only says when one needs the person.
  const automated = useAutomatedChats(true, pathname)
  const { waiting, running } = attention(automated.chats, automated.needsYou)
  // The user's own text for these entries (ui.json strings).
  const uiString = useUiString()
  const allLabel = uiString('nav.allChats', t(allChatsDestination.labelKey))
  const badge = waiting > 0
    ? t('automatedWaiting', { count: waiting })
    : running > 0 ? t('automatedRunning', { count: running }) : ''
  const preload = () => preloadRoute('/app/chats')

  const renderChat = (c, isPinned = false) => {
    const name = c.name || t('untitledChat')
    const deleteLabel = t('chats:list.deleteNamed', { title: name })
    return (
      <div className="sidebar-chat-row" key={c.id}>
        <NavLink
          to={`/app/chats/${encodeURIComponent(c.id)}`}
          onClick={onClose}
          onMouseEnter={preload}
          onFocus={preload}
          onTouchStart={preload}
          className={({ isActive }) => `nav-item nav-item--sub nav-chat${isActive ? ' active' : ''}`}
          data-testid="sidebar-chat"
        >
          <span className="nav-label">{name}</span>
          {c.running && <Icon name="spinner" spin className="nav-chat__busy" aria-label={t('chatRunning')} />}
        </NavLink>
        <div className="sidebar-chat-row__action">
          {!isIncognitoChat(c.id) && (
            <Button
              ref={restorePinFocus.current === c.id ? (button) => {
                if (button) {
                  button.focus({ preventScroll: true })
                  restorePinFocus.current = null
                }
              } : undefined}
              size="sm" variant={isPinned ? 'secondary' : 'ghost'} icon="pin"
              aria-pressed={isPinned} aria-label={t('pinChat', { title: name })}
              title={t(isPinned ? 'unpinChat' : 'pinChat', { title: name })}
              onClick={(event) => {
                restorePinFocus.current = event.detail === 0 ? c.id : null
                const existing = currentPins.current
                savePins(isPinned ? existing.filter(id => id !== c.id) : [c.id, ...existing])
              }}
            />
          )}
          <Button
            size="sm" variant="danger-ghost" icon="trash"
            aria-label={deleteLabel} title={deleteLabel}
            onClick={() => { if (request({ id: c.id, name })) onClose?.() }}
          />
        </div>
      </div>
    )
  }

  return (
    <div className="sidebar-section sidebar-chats" role="group" aria-labelledby="sidebar-chats-title" data-testid="sidebar-chats">
      <div className="sidebar-chats__head">
        <span id="sidebar-chats-title" className="sidebar-section-title">{uiString('nav.recentChats', t('groups.recent'))}</span>
        <button
          type="button" className="sidebar-chats__new" data-testid="sidebar-new-chat"
          title={collapsed ? newChatLabel : undefined}
          aria-label={newChatLabel}
          onClick={() => { navigate('/app'); onClose?.() }}
        >
          <Icon name="plus" aria-hidden="true" />
        </button>
      </div>
      {pinned.length > 0 && (
        <div>
          <h3 className="sidebar-section-title">{t('groups.pinned')}</h3>
          {pinned.map(c => renderChat(c, true))}
        </div>
      )}
      {groups.map(group => (
        <div key={group.id ?? ''}>
          {(group.name || !group.id) && (
            <h3 className="sidebar-section-title">{group.name || t('projects:composer.none')}</h3>
          )}
          {group.chats.map(c => renderChat(c))}
        </div>
      ))}
      <NavLink
        to={allChatsDestination.path}
        end
        onClick={onClose}
        className={({ isActive }) => `nav-item nav-chat-all${isActive ? ' active' : ''}`}
        title={collapsed ? allLabel : undefined}
        data-testid="sidebar-all-chats"
      >
        <Icon name={allChatsDestination.icon} className="nav-icon" aria-hidden="true" />
        <span className="nav-label">{allLabel}</span>
        {waiting > 0 && <span className="nav-chat-all__badge" data-testid="sidebar-automated-badge" title={badge} aria-label={badge}>{waiting > 9 ? '9+' : waiting}</span>}
        {waiting === 0 && running > 0 && <span className="nav-chat-all__dot" data-testid="sidebar-automated-running" title={badge} role="img" aria-label={badge} />}
      </NavLink>
      {pending && createPortal(
        <HomeUndoToast
          key={pending.id}
          message={t('chat:menu.deleted', { title: pending.name })}
          onUndo={undo}
          onExpire={commit}
          duration={CHAT_UNDO_MS}
          undoLabel={t('chat:menu.undo')}
          dismissLabel={t('chat:menu.dismiss')}
          testId="sidebar-chat-undo-toast"
        />,
        document.body,
      )}
    </div>
  )
}
