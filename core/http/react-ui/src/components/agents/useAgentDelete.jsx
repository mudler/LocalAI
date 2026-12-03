/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'
import ConfirmDialog from '../ConfirmDialog'
import { Link } from 'react-router-dom'
import { chatAgentsApi, chatChangesApi, chatMemoryApi } from '../../utils/api'
import { automationHref } from './agentAutomations'
import { downloadFrom } from '../../utils/chatThread'
import { agentNoteCount } from '../../utils/memoryFiles'
import { deleteAgentWithUndo } from './agentUndo'
import './agentmemory.css'

const CHOICES = ['keep', 'export', 'delete']

// The dialog of an agent that has notes of its own: keep them, export them and
// delete them, or delete them. Keep is the default.
function NotesDialog({ pending, onConfirm, onCancel }) {
  const { t } = useTranslation('chats')
  const [choice, setChoice] = useState('keep')
  return (
    <ConfirmDialog
      open
      danger
      title={t('agentMemory.delete.title', { name: pending.agent.name })}
      confirmLabel={t('agentMemory.delete.confirm')}
      onConfirm={() => onConfirm(choice)}
      onCancel={onCancel}
      message={(
        <div className="am-del" data-testid="agent-delete-notes">
          <p className="am-del__ask">{t('agentMemory.delete.ask', { count: pending.count })}</p>
          <fieldset className="am-del__opts">
            <legend className="sr-only">{t('agentMemory.delete.legend')}</legend>
            {CHOICES.map((c) => (
              <label key={c} className={`am__card${choice === c ? ' am__card--on' : ''}`} data-testid={`agent-delete-notes-${c}`}>
                <input type="radio" name="agent-delete-notes" value={c} checked={choice === c} onChange={() => setChoice(c)} />
                <span className="am__text">
                  <span className="am__title">{t(`agentMemory.delete.${c}.title`)}{c === 'keep' && <span className="am__tag">{t('agentMemory.delete.default')}</span>}</span>
                  <span className="am__body">{t(`agentMemory.delete.${c}.body`)}</span>
                </span>
              </label>
            ))}
          </fieldset>
        </div>
      )}
    />
  )
}

// The dialog of an agent that automations use: they would fail their next
// run, so the delete waits for a clear yes.
function InUseDialog({ pending, onConfirm, onCancel }) {
  const { t } = useTranslation('agents')
  return (
    <ConfirmDialog
      open
      danger
      title={t('usedBy.deleteTitle', { name: pending.agent.name })}
      confirmLabel={t('usedBy.deleteAnyway')}
      onConfirm={onConfirm}
      onCancel={onCancel}
      message={(
        <div data-testid="agent-delete-in-use">
          <p>{t('usedBy.deleteAsk', { count: pending.used.length })}</p>
          <ul className="am-del__list">
            {pending.used.map((a) => <li key={`${a.kind}:${a.id}`}><Link to={automationHref(a)} onClick={onCancel}>{a.name}</Link></li>)}
          </ul>
        </div>
      )}
    />
  )
}

// Deleting an agent. An agent that automations use asks first, with the
// list. An agent with no notes of its own is deleted as before,
// with the Undo window and no question. An agent with notes asks first what
// to do with them. Export downloads the notes as a zip file before the delete;
// delete moves them to the Trash; keep leaves them on the Memory page under
// Deleted agents. `ask(agent, after)` starts it; `dialog` goes in the page.
export function useAgentDelete({ addToast, t, onDeleted }) {
  const [pending, setPending] = useState(null)
  const [inUse, setInUse] = useState(null)

  const run = useCallback((agent, memory, after, force) => {
    deleteAgentWithUndo(agent, { addToast, t, onDeleted, memory, force })
    after?.()
  }, [addToast, t, onDeleted])

  const askNotes = useCallback(async (agent, after, force) => {
    let count = 0
    try {
      count = agentNoteCount((await chatChangesApi.contextFiles())?.groups, agent.id)
    } catch {
      // Notes that cannot be counted are not a reason to block the delete: the
      // default keeps them.
    }
    if (count === 0) { run(agent, undefined, after, force); return }
    setPending({ agent, count, after, force })
  }, [run])

  const ask = useCallback(async (agent, after) => {
    let used = []
    try {
      used = (await chatAgentsApi.automations(agent.id))?.automations || []
    } catch {
      // A list that cannot be read does not block the delete: the server
      // refuses it while automations use the agent, and the toast says so.
    }
    if (used.length) { setInUse({ agent, used, after }); return }
    askNotes(agent, after, false)
  }, [askNotes])

  const dialog = inUse ? (
    <InUseDialog
      pending={inUse}
      onCancel={() => setInUse(null)}
      onConfirm={() => {
        const { agent, after } = inUse
        setInUse(null)
        askNotes(agent, after, true)
      }}
    />
  ) : pending && (
    <NotesDialog
      pending={pending}
      onCancel={() => setPending(null)}
      onConfirm={(choice) => {
        const { agent, after, force } = pending
        setPending(null)
        if (choice === 'export') downloadFrom(chatMemoryApi.exportUrl('agent', agent.id))
        run(agent, choice === 'keep' ? 'keep' : 'delete', after, force)
      }}
    />
  )
  return { ask, dialog }
}
