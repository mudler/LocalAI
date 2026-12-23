import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  chatName, consentOf, currentPlaces, deliveryProblem, grantLabels, groupPlaces, markers, pickOptions, placeLabel, savedChannels, togglePlace, verificationNeed, pickerPlaces, pausedChannels, sentToPlaces, sendsTo, channelName,
} from '../../src/components/places/placesModel.js'
import { undoAllowed } from '../../src/addons/delegationModel.js'
import { placesRequest } from '../../src/components/places/placesCalls.js'

const words = { inbox: 'LocalAI notifications', own: 'Your chat', nameless: { channel: 'Unnamed channel', group: 'Unnamed group', direct: 'Direct chat' } }
const place = (id, extra) => ({ id, binding: 'b1', name: id, type: 'channel', state: 'ok', suggested: false, unverified: false, unknown: false, ...extra })
const data = {
  places: [
    place('ops', { suggested: true, unverified: true }),
    place('dev', { binding: 'b2', state: 'unavailable', reason: 'off' }),
    place('random'),
    { id: 'inbox', name: '', type: 'inbox', state: 'ok' },
  ],
  bindings: [{ id: 'b1', name: 'Bot A', kind: 'slack' }, { id: 'b2', name: 'Bot B', kind: 'discord' }],
  grants: [{ place: 'random', destinationId: 'd1', binding: 'b1', name: 'random', type: 'channel', receives: true }, { place: 'dev', destinationId: 'd2', binding: 'b2', name: 'dev' }],
  channels: [{ binding: 'b1', channel: 'C1', place: 'ops' }, { binding: 'b1', channel: 'C2', place: 'random' }],
}

test('a place is named by its chat and its bot', () => {
  assert.equal(placeLabel(data.places[0], data, words), '#ops · Bot A')
  assert.equal(placeLabel(data.places[3], data, words), 'LocalAI notifications')
  assert.equal(chatName(place('x', { name: '#general' }), words), '#general')
  assert.equal(chatName(place('3f9a0c', { name: '' }), words), 'Unnamed channel 3f9a')
  assert.equal(chatName(place('x', { name: 'Team', type: 'group' }), words), 'Team')
  assert.equal(chatName(place('x', { type: 'own' }), words), 'Your chat')
  assert.deepEqual(grantLabels(data, words), ['#random · Bot A', 'dev · Bot B'])
})

test('places group into suggested, other and unavailable, and search matches the bot and the platform', () => {
  const all = groupPlaces(data, { words })
  assert.deepEqual(all.suggested.map((p) => p.id), ['ops'])
  assert.deepEqual(all.other.map((p) => p.id), ['random', 'inbox'])
  assert.deepEqual(all.unavailable.map((p) => p.id), ['dev'])
  assert.deepEqual(groupPlaces(data, { words, inbox: false }).other.map((p) => p.id), ['random'])
  assert.deepEqual(groupPlaces(data, { words, query: 'DISCORD' }).unavailable.map((p) => p.id), ['dev'])
  assert.deepEqual(groupPlaces(data, { words, query: 'bot a' }).other.map((p) => p.id), ['random'])
})

test('a row warns about direct chats, strangers and unverified readers', () => {
  assert.deepEqual(markers(place('a', { unverified: true, unknown: true })), ['strangers', 'unverified'])
  assert.deepEqual(markers(place('a', { type: 'direct', unverified: true })), ['direct'])
  assert.deepEqual(markers(place('a', { type: 'own', unverified: false })), [])
})

test('the current choice selects only places that can be picked', () => {
  const current = [{ destinationId: 'd2' }, { destinationId: 'd1' }]
  // A current target that cannot be picked now stays chosen: the add-on must
  // not lose it by opening the picker.
  assert.deepEqual(currentPlaces(data, current, { multiple: true }), ['random', 'dev'])
  assert.deepEqual(currentPlaces(data, { destinationId: 'd1' }), ['random'])
  assert.deepEqual(currentPlaces(data, { destinationId: 'gone' }), [])
  assert.deepEqual(currentPlaces(data, undefined), [])
  assert.deepEqual(togglePlace(['a'], 'b', false), ['b'])
  assert.deepEqual(togglePlace(['a'], 'b', true), ['a', 'b'])
  assert.deepEqual(togglePlace(['a', 'b'], 'a', true), ['b'])
})

test('the consent names the places and who else can read', () => {
  assert.deepEqual(consentOf(data, ['ops', 'inbox'], words), { posts: ['#ops · Bot A'], inbox: true, unverified: ['#ops'] })
})

test('only me needs a verified account of the person, and an ending one is said', () => {
  const b = (state) => ({ verification: { state } })
  assert.equal(verificationNeed(b('none'), 'me'), 'none')
  assert.equal(verificationNeed(b('none'), 'verified'), '')
  assert.equal(verificationNeed(b('expired'), 'verified'), 'expired')
  assert.equal(verificationNeed(b('expiring'), 'me'), 'expiring')
  assert.equal(verificationNeed(b('expiring'), 'everyone'), '')
  assert.equal(verificationNeed(b('verified'), 'me'), '')
  const nobody = { verification: { state: 'none' }, verified: 0 }
  assert.equal(verificationNeed(nobody, 'verified'), 'nobody')
  assert.equal(verificationNeed({ ...nobody, verified: 2 }, 'verified'), '')
  assert.equal(verificationNeed(nobody, 'everyone'), '')
})

test('a failed delivery keeps the platform code and words', () => {
  assert.deepEqual(deliveryProblem({ reason: 'channel_not_found', error: 'no such channel' }), { word: '', code: 'channel_not_found', detail: 'no such channel' })
  assert.deepEqual(deliveryProblem({ reason: 'queue_full' }), { word: 'queue_full', code: '', detail: '' })
})

test('saved channels are kept, paused when not approved, and hidden once confirmed as a place', () => {
  const approved = [{ id: 'C1', label: '#ops' }]
  assert.deepEqual(savedChannels(data, approved, 'b1', ['C1', 'C2', 'C3']), [
    { id: 'C1', label: '#ops', paused: false, place: 'ops' },
    { id: 'C3', label: 'C3', paused: true, place: '' },
  ])
  assert.equal(savedChannels({ ...data, grants: [] }, [], 'b1', ['C2'])[0].place, 'random')
})

test('the options of pickPlace are checked', () => {
  assert.deepEqual(pickOptions(), { purposes: [], resourceId: '', current: [], multiple: false, inbox: false })
  assert.equal(pickOptions({ current: { connectionId: 'c', destinationId: 'd' } }).current.length, 1)
  assert.throws(() => pickOptions({ purposes: ['Bad Purpose'] }), TypeError)
  assert.throws(() => pickOptions({ current: {} , resourceId: 4 }), TypeError)
})

test('writes of places carry the confirmation of the person', () => {
  const put = placesRequest({ op: 'put', addonId: 'notes', place: 'p1' })
  assert.deepEqual([put.method, put.path, put.headers['X-LocalAI-Confirm'], put.body], ['PUT', '/api/addons/notes/places', 'notes', { place: 'p1', answer: 'me' }])
  assert.equal(placesRequest({ op: 'get', addonId: 'notes', resourceId: 'r 1', purposes: ['a', 'b'], refresh: true }).path,
    '/api/addons/notes/places?resource=r+1&purpose=a&purpose=b&refresh=true')
  assert.equal(placesRequest({ op: 'delete', addonId: 'notes', destinationId: 'a/b' }).path, '/api/addons/notes/places/a%2Fb')
  assert.throws(() => placesRequest({ op: 'get', addonId: '../x' }), TypeError)
  assert.throws(() => placesRequest({ op: 'test', addonId: 'notes' }), TypeError)
})

test('a granted place whose connection is gone is still listed for the add-on that has it', () => {
  const gone = { ...data, grants: [{ place: 'old', destinationId: 'd9', binding: 'b9', name: 'old', type: 'channel', state: 'unavailable', reason: 'removed' }] }
  assert.deepEqual(currentPlaces(gone, { destinationId: 'd9' }), ['old'])
  const listed = pickerPlaces(gone, ['old'], { inbox: true }).find((p) => p.id === 'old')
  assert.deepEqual([listed.state, listed.reason], ['unavailable', 'removed'])
})

test('places the add-on has form their own group and are not suggested again', () => {
  const groups = groupPlaces({ ...data, grants: [{ place: 'ops', destinationId: 'd3', binding: 'b1' }, { place: 'dev', destinationId: 'd2', binding: 'b2' }] }, { words, adding: true })
  assert.deepEqual(groups.added.map((p) => p.id), ['ops', 'dev'])
  assert.deepEqual(groups.suggested, [])
  assert.deepEqual(groups.other.map((p) => p.id), ['random', 'inbox'])
})

test('a place the person adds says so, and one the add-on asked for can still be added', () => {
  assert.deepEqual(placesRequest({ op: 'put', addonId: 'notes', place: 'p1', receives: true }).body, { place: 'p1', answer: 'me', receives: true })
  const granted = { ...data, grants: [{ place: 'ops', destinationId: 'd3', binding: 'b1', receives: false }, { place: 'dev', destinationId: 'd2', binding: 'b2', receives: true }] }
  assert.deepEqual(groupPlaces(granted, { words, adding: true, receiving: true }).added.map((p) => p.id), ['dev'])
})

test('paused channels are those neither approved nor confirmed as a place', () => {
  const view = [{ id: 'b1', channels: [{ id: 'C1', label: '#ops' }] }]
  const d = { ...data, channels: [{ binding: 'b1', channel: 'C1', place: 'ops' }, { binding: 'b1', channel: 'C2', place: 'random' }, { binding: 'b1', channel: 'C9', place: 'nine' }], grants: [] }
  assert.deepEqual(pausedChannels(d, view).map((c) => [c.binding, c.id, c.place]), [['b1', 'C2', 'random'], ['b1', 'C9', '']])
})

test('one rail entry says where it sends: the places, then the default connections', () => {
  const lines = [{ id: 'binding', title: 'Messages you', text: 'Results on Bot A' }, { id: 'model', text: 'm' }]
  assert.deepEqual(sentToPlaces(lines, 'Sends to', '#ops · Bot A').map((l) => [l.id, l.text]), [['places', '#ops · Bot A. Results on Bot A'], ['model', 'm']])
  assert.deepEqual(sentToPlaces(lines, 'Sends to', '').map((l) => l.id), ['binding', 'model'])
})

test('places that get unnamed messages are told apart from those that only the add-on names', () => {
  assert.deepEqual(grantLabels(data, words, true), ['#random · Bot A'])
  assert.deepEqual(grantLabels(data, words, false), ['dev · Bot B'])
  const t = (key, v) => `${key}(${v.places})`
  const join = (names) => names.join(' and ')
  assert.equal(sendsTo(data, words, t, join), '#random · Bot A. places.only(dev · Bot B)')
  assert.equal(sendsTo({ ...data, grants: data.grants.slice(1) }, words, t, join), 'places.only(dev · Bot B)')
  assert.equal(sendsTo({ ...data, grants: [] }, words, t, join), '')
})

test('undo never takes the delegation back while places exist', () => {
  assert.equal(undoAllowed({ op: 'clear' }, { places: ['d'] }), false)
  assert.equal(undoAllowed({ op: 'clear' }, { places: [] }), true)
  assert.equal(undoAllowed({ op: 'clear' }, {}), true)
  assert.equal(undoAllowed({ op: 'set' }, { places: ['d'] }), true)
})

test('removing a saved channel names the connection and the channel', () => {
  const r = placesRequest({ op: 'dropChannel', addonId: 'notes', binding: 'b 1', channel: 'C/2' })
  assert.deepEqual([r.method, r.path, r.headers['X-LocalAI-Confirm']], ['DELETE', '/api/addons/notes/places/channels?binding=b+1&channel=C%2F2', 'notes'])
})

test('a channel name has its mark once, and a quoted name none', () => {
  assert.equal(channelName('ops'), '#ops')
  assert.equal(channelName('#ops'), '#ops')
  assert.equal(channelName('\u201cops\u201d'), '\u201cops\u201d')
  assert.equal(channelName(undefined), '')
})
