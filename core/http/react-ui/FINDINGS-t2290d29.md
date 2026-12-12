# t2290d29: "Altri permessi" switches in the agent editor (findings only, no fix)

Static trace only: node/npm are not installed in the run environment, so no
test, build or browser repro was possible. No defect was found; this file
exists only so the findings travel with a draft PR. Delete it before any real fix.

## Traced, and found consistent
UI (src/):
- Switch (packages/ui-kit/src/Switch.jsx) is controlled (`checked`, aria-checked, onClick -> onChange(!checked)). Not `defaultChecked`.
- SwitchRow/ToolRow (components/chat/SwitchList.jsx, SwitchMenu.jsx): `checked={rowOn(r)}`, `onChange -> r.onToggle(next)`; rows are not memoized.
- useToolGroups grantRow(): `on: x.on`, `onToggle -> g.onToggle(name, on)`; no useMemo, so no stale rows.
- useAgentTools: `grantList = agentGrants(catalog, form.builtins)`; `setGrantsOn -> update('builtins', grantsAfter(form, [name], on))`.
- updateField in AgentCreate/AgentWizard is `setForm(prev => ({...prev, [name]: value}))`.
- AgentCreate init effect deps (id, isEdit, imported, attempt, search) are stable, so the form is not reset on re-render.
- agentPayload() always sends `builtins` (LIST_KEYS), trimmed and de-duplicated; `[]` is sent when the last grant is turned off.
- Grant names in the UI (toolOptions.js GROUP_OPTIONS/GRANT_SECTIONS) match core/services/studio/builtins/grants.go.
Server:
- ChatsAgentWrite.Builtins `json:"builtins"` -> agentIn -> SaveAgentWithFolders. `keepGrants` only when the field is nil (`[]` is non-nil, so it replaces).
- cleanGrants rejects unknown names with 400 (does not silently drop), de-duplicates; gorm Put/Get round-trips Builtins; agentOut returns `nz(Builtins)`.
- GET /agents/{id} and the PUT response both return the stored list.

## Minor real weakness (not the reported symptom)
useAgentTools.setGrantsOn computes the next list from the closed-over `form`, not from `prev`, so two toggles before a re-render can drop the first. A functional update would fix it.

## Not ruled out / missing
- Runtime behaviour: nothing was run. A Playwright/e2e run (e2e/agents-edit.spec.js style) toggling a grant, saving and reopening is the next step.
- Possible environment-specific causes: a service worker or HTTP cache serving an old GET /api/chats/agents/{id}, a stale built bundle, or a server older than the UI.
- Whether the reporter meant the messaging-connection capability page (BINDING_CAPS), which is a different screen from the agent editor.
