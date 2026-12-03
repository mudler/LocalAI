import assert from 'node:assert/strict'
import test from 'node:test'
import { TEMPLATES, templateDraft } from '../../src/utils/automationTemplates.js'
import { emptyDraft, triggerBody } from '../../src/utils/automationDraft.js'

test('each template of the empty list starts the wizard with a start that needs no add-on', () => {
  assert.ok(TEMPLATES.length >= 3)
  for (const tpl of TEMPLATES) {
    const d = templateDraft(emptyDraft(), tpl.id, 'Do it.')
    assert.ok(['schedule', 'file', 'webhook'].includes(d.kind), tpl.id)
    assert.equal(d.prompt, 'Do it.', tpl.id)
    assert.equal(d.start.addon, '', 'a template names no add-on')
    const body = triggerBody(d, { does: d.does, name: 'n', prompt: d.prompt, fields: [], delivery: null })
    assert.equal(body.prompt, 'Do it.')
  }
  const morning = templateDraft(emptyDraft(), 'morning', 'Plan')
  assert.equal(morning.task.schedule.preset, 'weekdays')
  assert.equal(morning.task.schedule.time, '08:00')
  assert.equal(templateDraft(emptyDraft(), 'intake', 'x').does, 'flow', 'the intake opens the editor with steps')
  assert.equal(templateDraft(emptyDraft(), 'nope', 'x').kind, emptyDraft().kind, 'an unknown template changes nothing')
})
