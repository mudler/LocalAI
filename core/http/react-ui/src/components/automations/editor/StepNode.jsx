/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { memo } from 'react'
import { useTranslation } from 'react-i18next'
import { Handle, Position } from '@xyflow/react'
import Icon from '../../Icon'
import { RUN_TONE } from './bits'

// One step on the canvas: a header with its kind and title, the fields it
// takes on the left and the fields it gives on the right, each with its own
// port. The diamond at the right of the header starts a "then" line, which
// orders two steps and carries no data.
function StepNode({ data, selected }) {
  const { t } = useTranslation('agents')
  const { step, kind, title, takes, gives, linked, state, problems, approval, each, readOnly } = data
  const tone = state ? RUN_TONE[state] || 'idle' : problems ? 'error' : ''
  return (
    <div className={`au-node au-node--${step.kind}`} data-selected={selected || undefined} data-state={state || undefined} data-testid={`au-node-${step.id}`}>
      <div className="au-node__head">
        {step.kind !== 'start' && <Handle type="target" id="then-in" position={Position.Left} className="au-port au-port--then-in" isConnectable={!readOnly} />}
        <span className="au-node__tile" aria-hidden="true"><Icon name={kind.icon} /></span>
        <span className="au-node__names">
          <small>{t(kind.label)}</small>
          <b title={title}>{title}</b>
        </span>
        {(state || problems > 0) && (
          <span className={`au-node__pill au-node__pill--${tone}`} data-testid={`au-node-state-${step.id}`}>
            {state ? t(`automations.runs.status.${state}`) : t('automations.graph.problems', { count: problems })}
          </span>
        )}
        <Handle type="source" id="then" position={Position.Right} className="au-port au-port--then" isConnectable={!readOnly} title={t('automations.graph.then')} />
      </div>
      {(approval || each) && (
        <div className="au-node__marks">
          {each && <span className="au-node__mark"><Icon name="repeat" /> {t('automations.graph.each', { field: each })}</span>}
          {approval && (
            <span className={`au-node__mark${approval === 'asks' ? '' : ' au-node__mark--warn'}`} data-testid={`au-approval-${step.id}`} data-state={approval}>
              <Icon name="shield" /> {t(`automations.graph.approval_${approval}`)}
            </span>
          )}
        </div>
      )}
      {takes.length > 0 && (
        <ul className="au-node__ports au-node__ports--in">
          {takes.map((f) => (
            <li key={f.path} className="au-node__row" data-open={!linked.has(f.path) || undefined}>
              <Handle type="target" id={`in:${f.path}`} position={Position.Left} className="au-port" isConnectable={!readOnly} />
              {!linked.has(f.path) && <i className="au-node__dot" title={t('automations.graph.unlinked')} />}
              <span className="au-node__field">{f.path}</span>
              <span className="au-node__type">{t(`automations.types.${f.type || 'text'}`, { defaultValue: f.type })}</span>
            </li>
          ))}
        </ul>
      )}
      {gives.length > 0 && (
        <ul className="au-node__ports au-node__ports--out">
          {gives.map((f) => (
            <li key={f.path} className="au-node__row">
              <span className="au-node__type">{t(`automations.types.${f.type || 'text'}`, { defaultValue: f.type })}</span>
              <span className="au-node__field">{f.else ? t('automations.paths.elseShort') : f.rejected ? t('automations.ask.rejectedPort') : f.label || f.path}</span>
              <Handle type="source" id={`out:${f.path}`} position={Position.Right} className="au-port" isConnectable={!readOnly} />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

export default memo(StepNode)
