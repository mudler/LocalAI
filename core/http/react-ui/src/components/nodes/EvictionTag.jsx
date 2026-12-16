/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Tag } from '../ui'
import { evictionOf } from './nodeEviction'

// The value in force on a node, as one tag: "Allowed, from cluster", "Allowed,
// set on this node", "Never, set on this node" or "Never, from cluster". The
// accent marks a node that overrides the cluster.
export default function EvictionTag({ node }) {
  const { t } = useTranslation('swarm')
  const view = evictionOf(node)
  const text = t(view.labelKey)
  return <Tag tone={view.tone} icon={view.icon} title={text} className="wk-evict__tag" testId={`eviction-tag-${node.name}`}>{text}</Tag>
}
