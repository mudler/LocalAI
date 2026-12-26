import { backendControlApi } from './api'
import { causeOf, cleanError, reasonText } from './loadFailure'

// Try again, on the log page and on the Overview. The answer of the server says
// why the model still does not start, in the words of the failed load.
export async function retryLoad(model, t, addToast) {
  try {
    await backendControlApi.load({ model })
    addToast?.(t('logs.failure.retryOk', { model }), 'success')
  } catch (err) {
    const error = err.body?.message || err.message
    addToast?.(t('logs.failure.retryFailed', { model, message: reasonText(t, { cause: causeOf(error), message: cleanError(error) }) }), 'error')
  }
}
