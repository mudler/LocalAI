import { useState } from 'react'
import { useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../context/AuthContext'
import { useNavigation } from '../context/NavigationContext'
import { useHubAuth } from '../components/hub/useHubAuth'
import { pinState } from '../utils/addonTiles'

// What the Add-ons list and an add-on page offer for the sidebar pins. limit
// names the cap a press ran into: '' (none), 'own' or 'admin'.
export function useAddonPins() {
  const nav = useNavigation()
  const { isAdmin, authEnabled, hasFeature } = useAuth()
  const { features } = useHubAuth()
  const [limit, setLimit] = useState('')
  const { addToast } = useOutletContext() || {}
  const { t } = useTranslation('addons')
  const attempt = async (action) => {
    try {
      await action()
    } catch (error) {
      addToast?.(t('drawer.pinFailed', { message: error.message }), 'error')
    }
  }
  // A person who has the Navigation editor orders the sidebar there. The legacy
  // sidebar has no entries to arrange, so it keeps the menu actions.
  const canArrange = features.addon_navigation !== false && features.chats !== false && hasFeature('chats')

  const onPin = (id) => attempt(async () => { if ((await nav.toggle(id)).needsUnpin) setLimit('own') })
  const onPinForAll = (id) => attempt(async () => { if ((await nav.toggleForAll(id)).full) setLimit('admin') })

  const menuProps = (id) => {
    const state = pinState(id, nav)
    return {
      pinned: state === 'own' || state === 'admin',
      onPin: () => onPin(id),
      onMove: state === 'own' && !canArrange ? (delta) => attempt(() => nav.move(id, delta)) : undefined,
      // Without accounts there is one person, so "everyone" means nothing.
      forAll: isAdmin && authEnabled ? nav.globalIds.includes(id) : undefined,
      onPinForAll: () => onPinForAll(id),
    }
  }
  return { menuProps, limit, closeLimit: () => setLimit('') }
}
