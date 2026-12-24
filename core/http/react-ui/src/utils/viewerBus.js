// How a thumbnail or a chip asks for the large viewer, from anywhere in the
// app. The viewer is drawn once (components/viewer/FileViewerHost). A page
// that knows all the files around one (a chat) registers them, so previous and
// next step through them.
import { viewerList } from './viewerModel.js'

let listener = null
let collection = null

export function subscribeViewer(fn) {
  listener = fn
  return () => { if (listener === fn) listener = null }
}

export function setViewerCollection(fn) {
  collection = fn
  return () => { if (collection === fn) collection = null }
}

// item is one of utils/viewerModel; siblings is the list around it when no
// page registered one that holds it.
export function openViewer(item, siblings) {
  listener?.(viewerList(item, siblings, collection?.()))
}
