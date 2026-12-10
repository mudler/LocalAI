import { stateOf } from './splitWorkersModel.js'

// The state of a model-split worker as a word and, when something is wrong, a
// second line. `t` reads the cluster namespace. The full warning is in the
// notice above the list and on the page of the worker.
const WORDS = {
  online: ['online', ''],
  offline: ['offline', ''],
  slow: ['slow', 'throughRelay'],
  limited: ['notUsed', 'publicRelay'],
  refused: ['refused', ''],
}

export function splitStatusOf(worker, t) {
  const { key, tone } = stateOf(worker)
  const [word, reason] = WORDS[key]
  const waiting = worker.node_id && worker.node_offline
  return {
    tone: waiting && tone === 'ok' ? 'warn' : tone,
    word: t(`status.split.${word}`),
    reason: waiting ? t('status.split.nodeOffline') : reason ? t(`status.split.${reason}`) : '',
    title: worker.error || '',
  }
}
