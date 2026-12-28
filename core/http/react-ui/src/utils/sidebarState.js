import { readStored, writeStored } from './storage.js'

// Whether the sidebar is folded, and which of its sections are open. The
// Sidebar writes them; the shell, the boot screen and the chat page only read
// them, and hear a change through the 'sidebar-collapse' window event.
const COLLAPSED = 'sidebar.collapsed'
const SECTIONS = 'sidebar.sections'

export const readSidebarCollapsed = () => readStored(COLLAPSED, ['localai_sidebar_collapsed']) === 'true'
export const writeSidebarCollapsed = (collapsed) => writeStored(COLLAPSED, String(collapsed))
export const readSidebarSections = () => readStored(SECTIONS, ['localai_sidebar_sections'])
export const writeSidebarSections = (state) => writeStored(SECTIONS, JSON.stringify(state))

export const sidebarChatPinsKey = (userId) => userId
  ? `sidebar.chatPins.account.${encodeURIComponent(userId)}`
  : 'sidebar.chatPins.local'

export function parseSidebarChatPins(value) {
  try {
    const ids = JSON.parse(value)
    return Array.isArray(ids) ? [...new Set(ids.filter(id => typeof id === 'string' && id))] : []
  } catch {
    return []
  }
}
