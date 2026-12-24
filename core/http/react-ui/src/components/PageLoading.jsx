// SPDX-License-Identifier: MIT
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import './page-loading.css'

export default function PageLoading({ connecting = false, label, testId, className = '' }) {
  // The shell can appear before the translations arrive.
  const { t, ready } = useTranslation('common', { useSuspense: false })
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => setVisible(true), 200)
    return () => clearTimeout(timer)
  }, [])
  const status = connecting
    ? (ready ? t('pageLoad.connecting') : 'Connecting to LocalAI')
    : (ready ? t('pageLoad.waiting') : 'Waiting for LocalAI')
  return (
    <div className={`page-loading ${className}`} data-testid={testId} role="status" aria-busy="true" aria-label={label || status}>
      {visible && <span className="page-loading__ripple" aria-hidden="true" />}
    </div>
  )
}
