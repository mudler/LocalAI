import { chatAgentsApi } from '../../utils/api'

// Pauses or resumes a saved agent, says what happened and reads the page
// again. While an agent is paused the server starts no new run of it.
export function useAgentPause({ addToast, t, reload }) {
  return async (agent) => {
    const resume = Boolean(agent.paused)
    try {
      await (resume ? chatAgentsApi.resume(agent.id) : chatAgentsApi.pause(agent.id))
      addToast(t(resume ? 'pause.resumed' : 'pause.paused', { name: agent.name }), 'success')
      await reload()
    } catch (err) {
      addToast(t('pause.failed', { message: err.message }), 'error')
    }
  }
}
