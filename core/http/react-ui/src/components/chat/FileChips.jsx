import { memo, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
// eslint-disable-next-line no-unused-vars
import Button from '../ui/Button'
// eslint-disable-next-line no-unused-vars
import SearchField from '../ui/SearchField'
// eslint-disable-next-line no-unused-vars
import MoreRows from './MoreRows'
import { fileIcon, fileSize } from '../../utils/fileInfo'
import { undrawnImages } from '../../utils/chatMedia'
import { openViewer } from '../../utils/viewerBus'
import { fileItem, isMediaName } from '../../utils/viewerModel'
import useImageSrc from '../viewer/useImageSrc'
import './fileChips.css'

// A file that a turn created or changed, as a chip under the answer:
// "Created budget.xlsx · Open preview". The whole chip is one button. A
// picture, a PDF, a sound or a video opens in the large viewer; any other file
// opens the chat's preview pane.
//
//   path    the file's path in the user's files (the pane finds it by path)
//   name    what the chip says
//   size    the size in bytes, in the button's title
//   kind    'created' or 'changed'
//   onOpen  opens the pane on the file
//   files   the files of the same answer, for previous and next in the viewer
export function FileChip({ path, name, size, kind = 'created', onOpen, files }) {
  const { t } = useTranslation('chat')
  const verb = kind === 'changed' ? t('preview.chip.changed') : t('preview.chip.created')
  return (
    <button
      type="button"
      className="cx-fchip"
      data-testid="chat-file-chip"
      data-kind={kind}
      data-path={path}
      onClick={() => (isMediaName(name) ? view({ path, name, size }, files) : onOpen(path))}
      title={size > 0 ? `${name} · ${fileSize(size)}` : name}
      aria-label={t('preview.chip.label', { verb, name })}
    >
      <Icon name={fileIcon(name)} className="cx-fchip__icon" />
      <span className="cx-fchip__verb">{verb}</span>
      <span className="cx-fchip__name">{name}</span>
      <span className="cx-fchip__sep" aria-hidden="true">·</span>
      <span className="cx-fchip__open">{t('preview.open')}</span>
    </button>
  )
}

const view = (file, files) => openViewer(fileItem(file), (files || [file]).map(fileItem))

// An image the turn made, drawn under the answer: a thumbnail that opens the
// viewer. When it does not load it draws nothing (the file's chip is in the row),
// never a broken icon.
function ImageTile({ file, files }) {
  const { t } = useTranslation('chat')
  const [broken, setBroken] = useState(false)
  const src = useImageSrc(fileItem(file))
  if (broken) return null
  return (
    <li>
    <button
      type="button" className="cx-fimg" data-testid="chat-file-image" data-path={file.path}
      onClick={() => view(file, files)} aria-label={t('preview.chip.label', { verb: file.kind === 'changed' ? t('preview.chip.changed') : t('preview.chip.created'), name: file.name })}
    >
      <img src={src || undefined} alt={file.name} loading="lazy" onError={() => setBroken(true)} />
    </button>
    </li>
  )
}

// How many chips (and thumbnails) an answer draws. A turn can touch thousands
// of files, and one element each freezes the page: the rest is behind "+N more".
const SHOWN = 6
// How many chips the full list draws at a time.
const PAGE = 100

// Every file of an answer, in a box that scrolls, with a filter by name. Mounted
// only while it is open.
// eslint-disable-next-line no-unused-vars
function AllFiles({ id, files, onOpen }) {
  const { t } = useTranslation('chat')
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(PAGE)
  const needle = query.trim().toLowerCase()
  const found = useMemo(() => (needle ? files.filter(f => f.name.toLowerCase().includes(needle)) : files), [files, needle])
  return (
    <li className="cx-fchips__all" id={id} data-testid="chat-files-all">
      <SearchField value={query} onChange={(v) => { setQuery(v); setLimit(PAGE) }} label={t('preview.chip.filter')} testId="chat-files-filter" />
      {found.length === 0 && <p className="cx-fchips__none" role="status">{t('preview.chip.none')}</p>}
      <ul className="cx-fchips__list" aria-label={t('preview.chip.row')}>
        {found.slice(0, limit).map(f => <li key={f.path}><FileChip {...f} onOpen={onOpen} files={files} /></li>)}
        {found.length > limit && (
          <MoreRows count={limit} onMore={() => setLimit(n => n + PAGE)} label={t('preview.chip.showMore')} testId="chat-files-next" />
        )}
      </ul>
    </li>
  )
}

// The chips of one answer. files: [{ path, name, size, kind }]. An image the
// answer does not draw itself (text is the answer's markdown) also shows as a
// thumbnail above the chips, so an answer that only says "done" still shows
// what it made. Memoised: the page renders for every piece of a streamed
// answer, and the chips of the answers before it do not change.
export const FileChipRow = memo(function FileChipRow({ files, onOpen, text = '' }) {
  const { t } = useTranslation('chat')
  const [all, setAll] = useState(false)
  const allId = useId()
  const tiles = useMemo(() => undrawnImages(files || [], text).slice(0, SHOWN), [files, text])
  if (!files || files.length === 0) return null
  // One file over the limit is drawn: "+1 more" would take its place.
  const folded = files.length > SHOWN + 1
  const shown = folded ? files.slice(0, SHOWN) : files
  return (
    <ul className="cx-fchips" aria-label={t('preview.chip.row')} data-testid="chat-file-chips">
      {tiles.map(f => <ImageTile key={f.path} file={f} files={files} />)}
      {!all && shown.map(f => (
        <li key={`c-${f.path}`}><FileChip {...f} onOpen={onOpen} files={files} /></li>
      ))}
      {folded && all && <AllFiles id={allId} files={files} onOpen={onOpen} />}
      {folded && (
        <li>
          <Button size="sm" variant="ghost" onClick={() => setAll(v => !v)} aria-expanded={all} aria-controls={all ? allId : undefined} data-testid="chat-files-more">
            {all ? t('preview.chip.fewer') : t('preview.chip.more', { count: files.length - SHOWN })}
          </Button>
        </li>
      )}
    </ul>
  )
})

export default FileChip
