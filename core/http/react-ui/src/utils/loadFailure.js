// Why a model did not start, from what the server recorded and what the backend
// printed. The record of the server is the fact; the kind of problem is a guess
// from the text, and the viewer words it as one. The line itself is always
// shown next to it.

// In order: the first match wins, so a specific cause stands before a vague one.
const CAUSES = [
  ['gpuMemory', /cudaMalloc failed|CUDA out of memory|OutOfMemoryError|ErrorOutOfDeviceMemory|(?:unable|failed) to allocate (?:CUDA|Vulkan|ROCm|HIP|Metal|MTL|SYCL|OpenCL)/i],
  ['disk', /no space left on device|disk quota exceeded/i],
  ['hostMemory', /std::bad_alloc|cannot allocate memory|(?:unable|failed) to allocate (?:CPU|buffer)|DefaultCPUAllocator|\bMemoryError\b/i],
  ['sharedLibrary', /error while loading shared libraries|cannot open shared object file|library not loaded|DllNotFound/i],
  ['pythonModule', /ModuleNotFoundError|No module named/i],
  ['architecture', /unknown (?:model )?architecture|unsupported (?:model )?architecture|architectures? .* (?:is|are) not supported/i],
  ['badFile', /invalid magic|bad magic|bad GGUF version|failed to read (?:key-value|magic|header|tensor)|check_tensor_dims|tensor '[^']*' not found|has wrong (?:size|shape)|data is not within the file bounds|not all tensors loaded/i],
  ['missingFile', /no such file or directory|FileNotFoundError|failed to open '/i],
  ['backendMissing', /backend not found|no backend found with name/i],
  ['timeout', /deadline exceeded|timed out/i],
  ['outOfMemory', /out of memory/i],
]

export const causeOf = text => CAUSES.find(([, re]) => re.test(text || ''))?.[0] || ''

// Both clocks can be wrong by this much: the record is made by the server, the
// line is stamped by the machine that ran the backend.
const SLACK_LOCAL = 1_000
const SLACK_WORKER = 5_000

// The line that says why the load failed, or null. Only an error line printed
// during the load counts; a line of another run must not be blamed.
export function failingLine(lines, outcome) {
  if (!outcome || outcome.status !== 'failed') return null
  const slack = outcome.node_id ? SLACK_WORKER : SLACK_LOCAL
  const from = Date.parse(outcome.started_at) - slack
  const to = Date.parse(outcome.ended_at) + slack
  const errors = lines.filter(l => l.level === 'error' && l.ms >= from && l.ms <= to)
  return errors.find(l => causeOf(l.text)) || errors[0] || null
}

// The message in an error of the server, without what the layers around it add:
//   could not load model: rpc error: code = Internal desc = Failed to load
//   model: /models/x.gguf. Error: <what the backend said>; <said again>; ...
// A cluster adds the route and the worker in front:
//   routing model x.gguf: loading model x on node w1: no available nodes:
//   installing backend on node w1: worker replied with error: ...
const WRAPPER = /^(?:rpc error: code = \w+ desc =|failed to route model with internal loader:|routing model \S+:|loading model \S+(?: on node \S+)?:|no available nodes:|installing backend on node \S+:|worker replied with error:|installing backend from gallery:|backend process \S+ died during startup\. Last stderr:|failed to load model with internal loader:|could not load model:|loading model on node \S+:|Failed to load model: .*? Error:|failed to load model:(?! \/)|error:)\s*/i
export function cleanError(error) {
  let text = String(error ?? '').replace(/\s+/g, ' ').trim()
  for (let next = text.replace(WRAPPER, ''); next !== text; next = text.replace(WRAPPER, '')) text = next
  text = text.split('; ')[0].replace(/rpc error: code = \w+ desc = ?/gi, '').trim()
  return text.length > 300 ? `${text.slice(0, 299)}…` : text
}

// { line, cause, message } of a failed load. Without a line, the cause comes
// from the error that the server recorded. `message` is what to quote when the
// cause is not known.
export function explainFailure(lines, outcome) {
  const line = failingLine(lines, outcome)
  return { line, cause: causeOf(line?.text) || causeOf(outcome?.error), message: line?.short || cleanError(outcome?.error) }
}

// The sentence for the reader. The log page and the Overview both use it.
export function reasonText(t, { cause, message }) {
  if (cause) return t(`logs.cause.${cause}`)
  return message ? t('logs.failure.reported', { message }) : t('logs.failure.noReason')
}
