/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Background, BackgroundVariant, Panel, ReactFlow, ReactFlowProvider, applyNodeChanges, useNodesInitialized, useReactFlow, useStore } from '@xyflow/react'
import '@xyflow/react/dist/base.css'
import { approvalOf, connect, tidy } from '../../../utils/automationGraph'
import { fixedInputs, kindOf, portsOf } from '../nodes/registry'
import { Button } from '../../ui'
import StepNode from './StepNode'
import { heightOf, stepTitle } from './bits'

const NODE_TYPES = { step: StepNode }

// The view never fits below a size where the text of a step stays readable;
// a graph wider than the canvas scrolls instead. A phone may go smaller, so
// a short graph still shows whole.
const READABLE = 0.85
const fitOptions = () => ({
  padding: 0.12, maxZoom: 1,
  minZoom: typeof window !== 'undefined' && window.matchMedia?.('(max-width: 640px)').matches ? 0.55 : READABLE,
})

// Zoom out, the zoom level, zoom in and fit, in the controls of the kit.
function ZoomBar() {
  const { t } = useTranslation('agents')
  const flow = useReactFlow()
  const zoom = useStore((st) => st.transform[2])
  return (
    <Panel position="bottom-left" className="au-zoom" data-testid="au-zoom">
      <Button size="sm" variant="ghost" icon="minus" aria-label={t('automations.graph.zoomOut')} onClick={() => flow.zoomOut({ duration: 150 })} />
      <span className="au-zoom__level" aria-live="polite">{Math.round(zoom * 100)}%</span>
      <Button size="sm" variant="ghost" icon="plus" aria-label={t('automations.graph.zoomIn')} onClick={() => flow.zoomIn({ duration: 150 })} />
      <Button size="sm" variant="ghost" icon="maximize" aria-label={t('automations.graph.fit')} onClick={() => flow.fitView({ ...fitOptions(), duration: 200 })} />
    </Panel>
  )
}

function Canvas({ doc, ctx, selected, onSelect, onChange, onError, readOnly, states, problemsByStep, toolbar }) {
  const { t } = useTranslation('agents')
  const flow = useReactFlow()
  const nodesFromDoc = useMemo(() => doc.steps.map((s) => {
    const ports = portsOf(s, ctx)
    const linked = new Set(doc.links.filter((l) => l.to === s.id && l.input).map((l) => l.input))
    for (const name of fixedInputs(s)) linked.add(name)
    // A one-step automation hands the agent all the data of its start.
    if (ctx.simple) for (const f of ports.takes) linked.add(f.path)
    return {
      id: s.id, type: 'step', position: { x: s.x || 0, y: s.y || 0 },
      selected: s.id === selected, deletable: false, draggable: !readOnly,
      data: {
        step: s, kind: kindOf(s.kind), title: stepTitle(s, ctx, t), takes: ports.takes, gives: ports.gives, linked,
        state: states?.[s.id] || '', problems: problemsByStep?.[s.id] || 0, readOnly,
        approval: approvalMark(s, ctx.approvals), each: s.each?.field || '',
      },
    }
  }), [doc, ctx, selected, states, problemsByStep, readOnly, t])
  const [nodes, setNodes] = useState(nodesFromDoc)
  useEffect(() => setNodes(nodesFromDoc), [nodesFromDoc])

  // A graph too wide to fit at a readable size opens at its start, not at
  // its middle.
  const ready = useNodesInitialized()
  const paneWidth = useStore((st) => st.width)
  const placed = useRef(false)
  useEffect(() => {
    if (!ready || placed.current) return
    placed.current = true
    requestAnimationFrame(() => {
      const ns = flow.getNodes()
      if (!ns.length) return
      const b = flow.getNodesBounds(ns)
      const { x, y, zoom } = flow.getViewport()
      if (paneWidth && (b.x + b.width) * zoom + x > paneWidth) flow.setViewport({ x: 32 - b.x * zoom, y, zoom })
    })
  }, [ready, flow, paneWidth])

  const edges = useMemo(() => doc.links.map((l, i) => ({
    id: `l${i}`, source: l.from, target: l.to,
    sourceHandle: l.field ? `out:${l.field}` : 'then', targetHandle: l.input ? `in:${l.input}` : 'then-in',
    className: l.field ? 'au-edge au-edge--field' : 'au-edge au-edge--then',
    deletable: !readOnly && !kindOf(doc.steps.find((s) => s.id === l.to)?.kind).local,
    data: { index: i },
  })), [doc, readOnly])

  const onNodesChange = useCallback((changes) => setNodes((ns) => applyNodeChanges(changes.filter((c) => c.type !== 'remove'), ns)), [])
  const onNodeDragStop = useCallback((_e, _node, dragged) => {
    const at = new Map((dragged || []).map((n) => [n.id, n.position]))
    onChange({ ...doc, steps: doc.steps.map((s) => (at.has(s.id) ? { ...s, x: Math.round(at.get(s.id).x), y: Math.round(at.get(s.id).y) } : s)) }, { layout: true })
  }, [doc, onChange])

  const onConnect = useCallback((c) => {
    const target = doc.steps.find((s) => s.id === c.target)
    const field = c.sourceHandle?.startsWith('out:') ? c.sourceHandle.slice(4) : ''
    let input = c.targetHandle?.startsWith('in:') ? c.targetHandle.slice(3) : ''
    // A field dropped on the header of a step goes to the input of the same name.
    if (field && !input && target && portsOf(target, ctx).takes.some((f) => f.path === field)) input = field
    const r = connect(doc, field && input ? { from: c.source, field, to: c.target, input } : { from: c.source, to: c.target })
    if (r.error) { onError?.(r.error); return }
    onChange(r.doc)
  }, [doc, ctx, onChange, onError])

  const onEdgesDelete = useCallback((gone) => {
    const drop = new Set(gone.map((e) => e.data.index))
    onChange({ ...doc, links: doc.links.filter((_, i) => !drop.has(i)) })
  }, [doc, onChange])

  const tidyUp = () => {
    onChange(tidy(doc, heightOf(ctx)), { layout: true })
    setTimeout(() => flow.fitView({ ...fitOptions(), duration: 200 }), 30)
  }

  return (
    <ReactFlow
      nodes={nodes} edges={edges} nodeTypes={NODE_TYPES}
      onNodesChange={onNodesChange} onNodeDragStop={onNodeDragStop}
      onConnect={readOnly ? undefined : onConnect} onEdgesDelete={readOnly ? undefined : onEdgesDelete}
      onNodeClick={(_e, n) => onSelect(n.id)} onPaneClick={() => onSelect('')}
      nodesConnectable={!readOnly} edgesFocusable={!readOnly} elementsSelectable
      deleteKeyCode={readOnly ? null : ['Backspace', 'Delete']}
      fitView fitViewOptions={fitOptions()} minZoom={0.3} maxZoom={1.6}
      proOptions={{ hideAttribution: true }}
      aria-label={t('automations.graph.label')}
    >
      <Background variant={BackgroundVariant.Dots} gap={18} size={1} />
      <ZoomBar />
      {!readOnly && (
        <Panel position="top-left" className="au-canvas-tools">
          {toolbar}
          <Button size="sm" variant="secondary" icon="sparkles" onClick={tidyUp} data-testid="au-tidy">{t('automations.graph.tidy')}</Button>
        </Panel>
      )}
    </ReactFlow>
  )
}

// The canvas of an automation: its steps and the lines between them. Drag
// from a field on the right of a step to a field on the left of another to
// pass it; drag from the diamond to run one step after another. Select a
// line and press Delete to remove it.
// The shield of a step: its approval is on and it asks first, or its
// approval is on but the approvals are off on the server and it runs
// without asking. A step whose approval is off has no shield.
function approvalMark(step, approvals) {
  if (!step.ask) return ''
  return approvalOf(step, approvals).skipped ? 'skipped' : 'asks'
}

export default function GraphCanvas(props) {
  return (
    <div className="au-canvas" data-testid="au-canvas">
      <ReactFlowProvider>
        <Canvas {...props} />
      </ReactFlowProvider>
    </div>
  )
}
