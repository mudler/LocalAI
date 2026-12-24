/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useMemo } from 'react'
import { labelIndex } from '../../utils/nodeLabelSuggestions'
import RuleSheet from '../swarm/RuleSheet'
import { usePlacement } from './usePlacement'

// The rule sheet of the Placement page, opened by the header's "New rule", a
// rule row, or a deep link. It lives in the shell so either view can open it
// and it survives a switch of view.
export default function PlacementSheet() {
  const { sheet, nodes, nodeStatus, aliases, rules, openRule, saveRule, closeSheet } = usePlacement()
  const labels = useMemo(() => labelIndex(nodes), [nodes])
  if (!sheet) return null
  return (
    <RuleSheet
      // Editing the existing rule in place of a new one starts the draft over.
      key={`${sheet.editing ? 'edit' : 'new'}:${sheet.initial?.model_name || ''}`}
      initial={sheet.initial}
      editing={sheet.editing}
      labels={labels}
      aliases={aliases}
      nodes={nodeStatus === 'ready' ? nodes : null}
      rules={rules.rules}
      onEdit={openRule}
      onSave={saveRule}
      onClose={closeSheet}
    />
  )
}
