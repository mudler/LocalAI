// The text of an automation file, as the import dialog reads it. No React, so
// a node test can drive it. The server checks the file again and strips what
// a file must not set.

export const AUTOMATION_FORMAT = 'localai.automation/1'

/** { file } for an automation file, { error: true } for other text, {} for none. */
export function parseAutomationFile(text) {
  if (!String(text || '').trim()) return {}
  try {
    const file = JSON.parse(text)
    if (file?.format === AUTOMATION_FORMAT && (file.start || file.workflow)) return { file }
  } catch {
    // Not JSON: said below.
  }
  return { error: true }
}

/** The name of the file of an exported automation. */
export function automationFilename(name) {
  const slug = String(name || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '')
  return `${slug || 'automation'}.json`
}
