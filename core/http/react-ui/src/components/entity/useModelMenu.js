import { useCallback } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../context/AuthContext'
import { modelMenuItems } from './modelActions'

// modelMenuItems bound to the calling page: the words, the role and the way
// back. `from` is the name of the page.
export function useModelMenu(from) {
  const { t } = useTranslation('common')
  const { isAdmin } = useAuth()
  const navigate = useNavigate()
  const location = useLocation()
  return useCallback(
    options => modelMenuItems({ t, isAdmin, navigate, location, from, ...options }),
    [t, isAdmin, navigate, location, from],
  )
}
