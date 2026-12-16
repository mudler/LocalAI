import test from 'node:test'
import assert from 'node:assert/strict'
import { fingerprintMatches } from '../../src/components/addons/publisherReview.js'

test('compares the complete SHA-256 digest, never an empty value or prefix', () => {
  const digest = 'ab'.repeat(32)
  assert.ok(fingerprintMatches(digest.toUpperCase(), `sha256:${digest}`))
  for (const invalid of ['', digest.slice(1), 'x'.repeat(64), digest + 'a', 'cb'.repeat(32)]) {
    assert.equal(fingerprintMatches(invalid, digest), false)
  }
  assert.equal(fingerprintMatches('', ''), false)
})

test('encodes the original bytes, not a JSON reserialization', async () => {
  const { rootBase64 } = await import('../../src/components/addons/publisherReview.js')
  const text = '{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1", "name":"ñ"}\r\n'
  assert.equal(await rootBase64(new Blob([text])), Buffer.from(text).toString('base64'))
})

test('does not upload oversized files, malformed JSON, keys or signature bundles', async () => {
  const { maxRootBytes, rootBase64 } = await import('../../src/components/addons/publisherReview.js')
  for (const text of ['', 'bad', 'x'.repeat(maxRootBytes + 1), '{"mediaType":"application/vnd.dev.sigstore.bundle+json;version=0.3"}', '{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1","secret":"-----BEGIN PRIVATE KEY-----"}']) {
    await assert.rejects(() => rootBase64(new Blob([text])))
  }
})

test('publisher refusals survive both a direct refusal and a failed journal status', async () => {
  const { describeInstallRefusal, describeOutcome, PUBLISHER_REFUSALS } = await import('../../src/components/addons/errors.js')
  const { runLifecycle } = await import('../../src/components/addons/lifecycleFlow.js')
  const { updateErrorKey } = await import('../../src/components/addons/updateState.js')
  const { upgradeFailureWords } = await import('../../src/components/addons/updateReview.js')
  const t = key => key
  for (const code of PUBLISHER_REFUSALS) {
    const key = code === 'publisher_policy_changed' ? 'publisher.stale' : `publisher.refusals.${code}`
    const error = { type: code, message: 'raw verifier detail' }
    assert.equal(describeInstallRefusal(error, t), key)
    const status = { phase: 'failed', failureCode: code }
    const out = await runLifecycle({ operationStatus: async () => status }, { submit: async () => ({ phase: 'running' }), waits: [] })
    assert.equal(describeOutcome(out.outcome, t, out.error), key)
    assert.equal(upgradeFailureWords(updateErrorKey(error), t), key)
  }
  assert.equal(describeOutcome('failed', t, { type: 'publisher_arbitrary' }), 'actions.failed')
})
