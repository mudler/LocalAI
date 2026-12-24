import { modelEditorPath, modelPath } from '../../utils/entityLinks.js'
import { fromState } from '../../utils/editorNav.js'
import { resetWalk } from '../../utils/modelWalk.js'

// The row menu of a model, as ActionMenu items. Every table that lists models
// builds its menu here, so the items keep one order, one wording and one rule
// for who sees them. The words are in the `common` namespace (`entity.*`).
//
//   name       the model the person reads in the row
//   t          translates `common:` keys
//   isAdmin    the model page and the editor are for admins only
//   navigate   the router's navigate
//   location   the calling page, so Back returns to it
//   from       the name of the calling page
//   onLogs     opens the logs; absent when the view has none
//   logsLabel  for a view whose logs item opens a choice first
//   stops      items that stop or unload, drawn after a divider
//   after      items that act on something else (a rule), after a divider
export function modelMenuItems({ name, t, isAdmin, navigate, location, from, onLogs, logsLabel, stops = [], after = [] }) {
  const open = to => () => {
    resetWalk()
    navigate(to, { state: fromState(location, from) })
  }
  const items = []
  if (isAdmin) {
    items.push(
      { key: 'open', icon: 'cube', label: t('common:entity.openModel'), onClick: open(modelPath(name)) },
      { key: 'edit', icon: 'edit', label: t('common:entity.editConfig'), onClick: open(modelEditorPath(name)) },
    )
  }
  if (onLogs) items.push({ key: 'logs', icon: 'terminal', label: logsLabel || t('common:entity.viewLogs'), onClick: onLogs })
  for (const group of [stops, after]) {
    if (group.length === 0) continue
    if (items.length > 0) items.push({ divider: true })
    items.push(...group)
  }
  return items
}
