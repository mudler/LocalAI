// Why a worker may not delete, what to do about it, and what the server said.
import { useTranslation } from 'react-i18next'
import { BLOCK_CODES } from '../../utils/nodeStorage'

export default function BlockedText({ block, hint }) {
  const { t } = useTranslation('admin')
  // A newer worker may send a code this page does not know.
  const code = BLOCK_CODES.includes(block.code) ? block.code : block.code === 'offline' ? 'offline' : 'other'
  return (
    <>
      <strong>{t(`storage.node.block.${code}.title`)}</strong>{' '}{hint || t(`storage.node.block.${code}.hint`)}
      {block.message && <span className="stg-sub dk-mono">{block.message}</span>}
    </>
  )
}
