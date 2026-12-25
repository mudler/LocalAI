// The rules of the log viewer, on what the backends print. The llama.cpp
// fixtures are captured output; the whisper ones follow the format of its Go
// wrapper ("[LEVEL] " and the text of whisper.cpp).
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { buildRows, clockOf, HIDDEN_LINE, levelOf, lineAt, linesAsText, mergeLines, prepareLine, shapeOf, sourceOf, stripAnsi } from '../../src/utils/logLines.js'
import { causeOf, explainFailure, failingLine } from '../../src/utils/loadFailure.js'

const T0 = Date.parse('2026-01-02T10:00:00Z')
const at = ms => new Date(T0 + ms).toISOString()
let seq = 0
const lines = (texts, { source = '', start = 0, step = 1 } = {}) => texts.map((text, i) => prepareLine({ timestamp: at(start + i * step), stream: 'stderr', text }, ++seq, source))
const fixture = (name, opts) => lines(readFileSync(new URL(`./fixtures/${name}.log`, import.meta.url), 'utf8').trimEnd().split('\n'), opts)
const day = clockOf(T0).day
const rowsOf = (list, opts) => buildRows(list, { today: day, ...opts })

test('the level letter of llama.cpp decides, whatever the words of the line say', () => {
  assert.equal(levelOf("0.00.009.511 E gguf_init_from_file: failed to open GGUF file '/models/missing.gguf' (No such file or directory)"), 'error')
  assert.equal(levelOf('0.02.885.882 W srv    load_model: --cache-disk is experimental'), 'warn')
  assert.equal(levelOf('0.02.913.702 I srv  parse_option: [TOOLS DEBUG] parse_options: WARNING - Tools NOT in data after extraction!'), '')
  assert.equal(levelOf('6.43.298.262 D set_abort_callback: failed = 0'), '')
})

test('a level tag decides for the other backends', () => {
  assert.equal(levelOf("[ERROR] whisper_init_from_file_with_params_no_state: failed to open '/models/ggml-base.bin'"), 'error')
  assert.equal(levelOf('[INFO ] whisper_model_load: loading model'), '')
  assert.equal(levelOf('[WARN ] whisper_model_load: WARN no tensors loaded from model file'), 'warn')
  assert.equal(levelOf('[DEBUG] Received 1 results'), '')
  assert.equal(levelOf('WARNING 12-25 10:00:00 [config.py:12] cannot use the fast path'), 'warn')
  assert.equal(levelOf('2026-01-02 10:00:00,123 - vllm.engine - ERROR - engine died'), 'error')
  assert.equal(levelOf('Dec 25 22:44:57 ERROR could not serve'), 'error')
  assert.equal(levelOf('Dec 25 22:44:57 DEBUG VRAM estimation from HF repo failed error=x'), '')
})

test('the words decide only for a line without a level', () => {
  for (const text of [
    'error: Also failed to init model as transcriber',
    'Traceback (most recent call last):',
    "ModuleNotFoundError: No module named 'vllm'",
    'torch.OutOfMemoryError: CUDA out of memory. Tried to allocate 2.00 GiB.',
    'panic: ./libgowhisper-fallback.so: cannot open shared object file: No such file or directory',
    './llama-cpp-fallback: error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory',
    'llama.cpp:47: fatal error',
  ]) assert.equal(levelOf(text), 'error', text)
  assert.equal(levelOf('FutureWarning: this argument is deprecated'), 'warn')
  for (const text of ['Server listening on 127.0.0.1:40000', 'done, 0 errors', 'error = 0', '  "top_k": 40,', 'stopping', 'Model loaded successfully']) assert.equal(levelOf(text), '', text)
  assert.equal(levelOf(HIDDEN_LINE), 'hidden')
})

test('a normal run of llama.cpp has no errors and only its own warnings', () => {
  const { counts } = rowsOf(fixture('llama-cpp-serving'))
  assert.equal(counts.errors, 0)
  assert.equal(counts.problems, 4)
})

test('colour codes do not reach the text', () => {
  assert.equal(stripAnsi('\u001b[90mDec 25\u001b[0m \u001b[1;34mDEBUG\u001b[0m x'), 'Dec 25 DEBUG x')
})

test('shapes ignore the uptime and the numbers', () => {
  const a = '0.03.183.258 I slot print_timing: id  0 | task 0 | total time =     268.07 ms /    52 tokens'
  const b = '9.10.183.258 I slot print_timing: id  3 | task 17 | total time =      99.10 ms /  1052 tokens'
  assert.equal(shapeOf(a), shapeOf(b))
  assert.notEqual(shapeOf(a), shapeOf('0.03.183.456 I slot      release: id  0 | task 0 | stop processing'))
  assert.equal(sourceOf(a), 'slot print_timing')
  assert.equal(sourceOf('0.03.392.256 I print_info: n_ctx_train           = 1048576'), 'print_info')
  assert.equal(sourceOf('[INFO ] whisper_model_load: n_vocab       = 51865'), 'whisper_model_load')
  assert.equal(sourceOf('Server listening on 127.0.0.1:40000'), '')
})

test('the load of llama.cpp folds to a few rows and loses no line', () => {
  const list = fixture('llama-cpp-loading')
  const { rows } = rowsOf(list)
  assert.ok(rows.length < list.length / 3, `${rows.length} rows of ${list.length} lines`)
  const metadata = rows.find(r => r.kind === 'metadata')
  assert.equal(metadata.lines.length, 25)
  assert.ok(rows.some(r => r.kind === 'block' && r.line.text.includes('print_info')))
  assert.equal(rows.reduce((n, r) => n + (r.lines?.length || 1), 0), list.length)
})

test('whisper output folds by its source', () => {
  const { rows } = rowsOf(fixture('whisper-loading'))
  assert.ok(rows.some(r => r.kind === 'block' && r.line.text.includes('whisper_model_load')))
  assert.equal(rows.at(-1).line.level, 'warn', 'the warning keeps its own row')
})

test('a fold opens, and a searched or linked line is never inside one', () => {
  const list = lines(['tick 1', 'tick 2', 'tick 3', 'tick 4'])
  const [folded] = rowsOf(list).rows
  assert.equal(folded.type, 'fold')
  assert.equal(folded.line.text, 'tick 4', 'the newest of the similar lines is shown')
  assert.equal(rowsOf(list, { open: new Set([folded.key]) }).rows.length, 5)
  const search = rowsOf(list, { query: 'TICK 3' })
  assert.deepEqual(search.rows.map(r => r.type), ['line', 'line', 'line', 'line'])
  assert.deepEqual(search.hits.map(h => h.text), ['tick 3'])
  assert.equal(rowsOf(list, { mark: list[1].seq }).rows.length, 4)
  assert.equal(rowsOf(list, { fold: false }).rows.length, 4)
})

test('a run does not hide a line of another level', () => {
  const { rows } = rowsOf(lines(['load 1', 'load 2', 'load 3', 'load 4 failed', 'load 5']))
  assert.deepEqual(rows.map(r => r.type), ['fold', 'line', 'line'])
})

test('Problems and Errors narrow the list', () => {
  const list = fixture('llama-cpp-missing')
  assert.equal(rowsOf(list, { level: 'errors' }).rows.length, 10)
  assert.equal(rowsOf(list, { level: 'problems' }).rows.length, 11)
  assert.equal(rowsOf(list, { query: 'gguf_init', onlyMatches: true }).rows.length, 2)
})

test('the merged view folds each worker on its own', () => {
  const a = lines(['tick 1', 'tick 2', 'tick 3'], { source: 'a', step: 10 })
  const b = lines(['tock 1', 'tock 2', 'tock 3'], { source: 'b', start: 5, step: 10 })
  const merged = mergeLines([a, b])
  assert.deepEqual(merged.map(l => l.source), ['a', 'b', 'a', 'b', 'a', 'b'])
  const { rows } = rowsOf(merged, { merged: true })
  assert.deepEqual(rows.map(r => [r.kind, r.line.source]), [['same', 'a'], ['same', 'b']])
})

test('a new day gets a row, today does not', () => {
  const list = lines(['one', 'two'], { step: 86_400_000 })
  assert.deepEqual(rowsOf(list).rows.map(r => r.type), ['line', 'day', 'line'])
  assert.equal(rowsOf(list, { today: '1999-01-01' }).rows[0].type, 'day')
})

test('times are always equally wide', () => {
  const { time, ms } = clockOf(new Date(2026, 0, 2, 9, 2, 9, 34).getTime())
  assert.equal(`${time}.${ms}`, '09:02:09.034')
  assert.equal(clockOf(NaN).time.length, 8)
})

test('an address finds its line, or the next one', () => {
  const list = lines(['one', 'two', 'three'], { step: 1000 })
  assert.equal(lineAt(list, list[1].timestamp).text, 'two')
  assert.equal(lineAt(list, at(1500)).text, 'three')
  assert.equal(lineAt(list, at(9000)), null)
  assert.equal(lineAt(list, 'x'), null)
})

test('the copied text names the worker', () => {
  const [l] = lines(['hello'], { source: 'n1' })
  assert.equal(linesAsText([l], () => 'gpu-1'), `${l.timestamp} gpu-1 stderr hello`)
  assert.equal(linesAsText([l]), `${l.timestamp} stderr hello`)
})

const failed = { status: 'failed', started_at: at(0), ended_at: at(500), error: 'rpc error: code = Internal desc = Failed to load model' }

test('the failing line is the first error that names a cause', () => {
  const cases = {
    'llama-cpp-missing': ['missingFile', 'gguf_init_from_file: failed to open GGUF file'],
    'llama-cpp-magic': ['badFile', 'invalid magic characters'],
    'llama-cpp-tensor': ['badFile', "tensor 'token_embd.weight' not found"],
    'whisper-missing': ['missingFile', 'failed to open'],
  }
  for (const [name, [cause, text]] of Object.entries(cases)) {
    const found = explainFailure(fixture(name), failed)
    assert.equal(found.cause, cause, name)
    assert.ok(found.line.text.includes(text), `${name}: ${found.line.text}`)
  }
})

test('lines of another run are not blamed, and a worker clock may differ a little', () => {
  const old = fixture('llama-cpp-missing', { start: -60_000 })
  assert.equal(failingLine(old, failed), null)
  assert.equal(explainFailure(old, { ...failed, error: 'backend not found: whisper' }).cause, 'backendMissing')
  const late = fixture('whisper-missing', { start: 4_000 })
  assert.equal(failingLine(late, failed), null)
  assert.ok(failingLine(late, { ...failed, node_id: 'n1' }))
  assert.equal(failingLine(old, { ...failed, status: 'loaded' }), null)
})

test('causes', () => {
  const cases = [
    ['ggml_backend_cuda_buffer_type_alloc_buffer: allocating 5120.00 MiB on device 0: cudaMalloc failed: out of memory', 'gpuMemory'],
    ['llama_model_load: error loading model: unable to allocate CUDA0 buffer', 'gpuMemory'],
    ['llama_model_load: error loading model: unable to allocate CPU buffer', 'hostMemory'],
    ['error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory', 'sharedLibrary'],
    ["ModuleNotFoundError: No module named 'vllm'", 'pythonModule'],
    ["error loading model architecture: unknown model architecture: 'qwen9'", 'architecture'],
    ['write /models/a.gguf: no space left on device', 'disk'],
    ['context deadline exceeded', 'timeout'],
    ['something else', ''],
  ]
  for (const [text, cause] of cases) assert.equal(causeOf(text), cause, text)
})
