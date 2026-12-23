/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Suspense, useEffect, useState } from 'react'
import { useLocation } from 'react-router-dom'
import { subscribeViewer } from '../../utils/viewerBus'
import { lazyWithReload } from '../../utils/chunkReload'

const FileViewer = lazyWithReload(() => import('./FileViewer'))

// The one large viewer of the app. It closes when the page changes: its files
// belong to the page that opened it.
export default function FileViewerHost() {
  const [open, setOpen] = useState(null)
  const { pathname } = useLocation()
  useEffect(() => subscribeViewer(setOpen), [])
  useEffect(() => { setOpen(null) }, [pathname])
  if (!open) return null
  return (
    <Suspense fallback={null}>
      <FileViewer
        items={open.items} index={open.index}
        onIndex={(index) => setOpen(o => (o ? { ...o, index } : o))}
        onClose={() => setOpen(null)}
      />
    </Suspense>
  )
}
