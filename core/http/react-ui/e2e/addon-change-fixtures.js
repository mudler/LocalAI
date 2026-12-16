// A stored turn in which add-ons changed things: five commands of a made-up SSH
// add-on (two of them left output files, one failed, one result is stored
// twice) and one undoable change of a Tables add-on. Used by
// chats-change-groups.spec.js.

export const HOST = 'ops@vm-1.example.test:22'
export const TABLES_RESOURCE = 'r0123456789abcdef0123456789abcde'

const hex = (n) => n.toString(16).padStart(32, '0')

export function outputFile(id, name, bytes, preview, truncated = false) {
  return { name, mediaType: 'text/plain', path: `/workspace/output/${hex(id)}/${name}`, savedBytes: bytes, state: 'complete', preview, previewTruncated: truncated }
}

function sshRun(op, command, { exitCode = 0, files = [] } = {}) {
  const applied = {
    chatOutputs: true, id: op, addonId: 'ssh', action: 'write', count: 0, undoable: false,
    reason: 'the add-on keeps no change set for it',
    result: { untrusted: true, status: { exitCode, timedOut: false, cancelled: false }, payloadOmitted: files.length > 0, files },
  }
  const doc = { kind: 'applied', tool: 'addon__ssh__run', applied, note: 'n', connection: `as Devbox, host ${HOST}`, connectionId: 'b1' }
  return `addon__ssh__run: ${JSON.stringify({ host: HOST, command })}\n${JSON.stringify(doc)}`
}

const DF = 'Filesystem      Size  Used Avail Use% Mounted on\n/dev/vda1        78G   41G   34G  55% /\ntmpfs           2.0G     0  2.0G   0% /dev/shm\n'
const JOURNAL = 'Dec 01 09:12:03 vm-1 web[812]: listening on :8080\nDec 01 09:14:27 vm-1 web[812]: GET /healthz 200 0.4ms\nDec 01 09:14:57 vm-1 web[812]: GET /healthz 200 0.3ms\n'

export function changeTurn({ unameFiles = [] } = {}) {
  const tablesDoc = {
    kind: 'applied', tool: 'addon__tables__rows-insert',
    applied: { id: 'o-tables-1', addonId: 'tables', resourceId: TABLES_RESOURCE, action: 'write', count: 2, undoable: true, changeId: 't0123abc', undo: 'Delete the 2 rows added to Incidents' },
    note: 'n',
  }
  const at = (s) => `2026-12-01T10:00:${String(s).padStart(2, '0')}Z`
  return [
    { seq: 1, turn: 1, role: 'user', text: 'Check the web service on the VM and log what you find.', at: at(0) },
    { seq: 2, turn: 1, role: 'tool', text: sshRun('o-ssh-1', 'uname -a', { files: unameFiles }), at: at(2) },
    { seq: 3, turn: 1, role: 'tool', text: sshRun('o-ssh-2', 'df -h', { files: [outputFile(1, 'stdout.txt', 1964, DF)] }), at: at(4) },
    { seq: 4, turn: 1, role: 'tool', text: sshRun('o-ssh-3', 'journalctl -u web --since today --no-pager', { files: [outputFile(2, 'stdout.txt', 48213, JOURNAL, true), outputFile(3, 'stderr.txt', 182, 'Hint: You are currently not seeing messages from other users.\n')] }), at: at(7) },
    { seq: 5, turn: 1, role: 'tool', text: sshRun('o-ssh-4', 'systemctl status web-worker', { exitCode: 3 }), at: at(8) },
    { seq: 6, turn: 1, role: 'tool', text: sshRun('o-ssh-5', 'ls -la /var/log/web'), at: at(9) },
    // The same operation stored a second time, as a confirmed result is.
    { seq: 7, turn: 1, role: 'tool', text: sshRun('o-ssh-5', 'ls -la /var/log/web').replace(/^addon__ssh__run: [^\n]*/, 'addon__ssh__run: confirmed'), at: at(9) },
    { seq: 8, turn: 1, role: 'tool', text: `addon__tables__rows-insert: {"table":"Incidents"}\n${JSON.stringify(tablesDoc)}`, at: at(11) },
    { seq: 9, turn: 1, role: 'assistant', text: 'The web service runs and answers its health check. The worker unit is stopped (exit code 3). The disk is 55% full. I added two rows to Incidents.', at: at(12) },
  ]
}

export const APPS = [
  { id: 'ssh', generation: 1, title: 'SSH' },
  { id: 'tables', generation: 3, title: 'Tables' },
]
