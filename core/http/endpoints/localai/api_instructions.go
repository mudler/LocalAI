package localai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/swagger"
	"github.com/mudler/xlog"
)

const swaggerDefsPrefix = "#/definitions/"

// instructionDef is a lightweight instruction definition that maps to swagger tags.
type instructionDef struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Intro       string   `json:"-"` // brief context not in swagger
}

var instructionDefs = []instructionDef{
	{Name: "motion", Description: "Live human pose capture with Protobuf over WebSocket.", Tags: []string{"motion"}, Intro: "Create /api/motion/sessions and negotiate localai.motion.v2 on /poses for binary Protobuf RGB uploads and pose outputs with JSON flow credits. Browsers can POST /api/motion/sessions/{id}/tickets for a single-use 30-second WebSocket ticket. No SONIC controller or offline export."},
	{Name: "agent-jobs", Description: "Agent tasks and jobs: saved prompt templates run in the background, with webhooks", Tags: []string{"agent-jobs"}, Intro: "A task is a prompt template ({{.name}} parameters) run by a model or a saved agent (agent_id); a job is one run of it, a background chat of its owner with origin job. POST /api/agent/tasks creates a task {name, model, agent_id, prompt, enabled, webhooks [{url, method, headers, payload_template}]}; GET, PUT and DELETE /api/agent/tasks/{id} read, replace and delete it; header values are never returned (sent back as [hidden] they keep their value). POST /api/agent/jobs/execute {task_id, parameters, images, videos, audios, files} or POST /api/agent/tasks/{name}/execute {parameters} starts a job and answers 201 {job_id, status, url} at once; attachments are base64 data URIs, an address is never fetched. GET /api/agent/jobs/{id} gives status (pending, running, completed, failed, cancelled), result, error, traces and the webhook delivery; GET /api/agent/jobs lists newest first (task_id, status, limit); POST .../jobs/{id}/cancel stops one, POST .../jobs/{id}/rerun runs it again, DELETE removes it with its chat. cron and multimedia_sources on a task are refused: schedule a saved agent with a trigger. A webhook to a private address is refused unless an administrator allows it. Needs the mcp_jobs feature (off by default); ?all_users=true gives an administrator a read-only view of every user's tasks and jobs."},
	{Name: "collections", Description: "Collections: the knowledge base of documents the chats can search, with files and followed URLs as sources", Tags: []string{"collections"}, Intro: "A collection is a set of files the server cuts into passages and embeds. GET and POST /api/collections list and create (POST {name}) the collections of the user; POST /api/collections/{name}/upload (multipart field file) adds a file; GET .../entries, .../entries/{entry} and .../entries-raw/{entry} read them; POST .../search {query, max_results} returns the best passages (a number above the passages stored returns all of them); DELETE .../entry/delete {entry} removes one; POST .../reset removes every entry and keeps the collection and its sources; GET, POST and DELETE .../sources follow a URL. Names with special characters must be URL-encoded. Each user sees their own collections and those other people shared with them: GET /api/collections lists them under shared (name is the name to use in the other calls, shared:<id> when the user has a collection of that name, role viewer or editor), shares gives the share of each own collection and sharing says whether the server shares; POST /api/collections/{name}/share returns the resource_id of an own collection in /api/shares/collection. A viewer searches and reads, an editor also uploads and deletes entries; sources, reset and sharing are the owner's (403 for a grantee, 404 for a collection that is not shared with the caller). The routes need the collections feature (off by default for a user); the service can be turned off with LOCALAI_DISABLE_COLLECTIONS. A saved agent can search a collection when it is granted in the agent's collections list. The deprecated path /api/agents/collections serves the same store with a Deprecation header."},
	{Name: "workspace", Description: "A live feed of the changes to your files, whoever made them", Tags: []string{"workspace"}, Intro: "GET /api/workspace/events streams server-sent events: a change event {revision, paths, kinds} when files in your home folder change, from any client, chat, trigger, connector or frontend. Paths are inside your home, without a leading slash; kinds are the kinds of the change sets (user, agent, upload, undo). Changes close together come as one event, about once a second at most. A resync event {revision} means some changes were left out: read again what you show. The event id is the revision; send it back as Last-Event-ID or ?after= to resume, otherwise the stream starts from now. A comment line comes every 25 seconds. You see only paths you may read. At most 8 streams per user (429 after). Needs the chats feature; 409 files_off when the server has no files."},
	{Name: "chats", Description: "Chats the server keeps: steering, sub-agents and live events", Tags: []string{"chats"}, Intro: "Automations: GET /api/chats/automations lists them and /api/chats/automations/catalog what they can be built from; GET /api/chats/triggers/{id}/export and /api/chats/workflows/{id}/export give a localai.automation/1 file with no secrets or permissions, POST /api/chats/automations/import {file, setup} makes it turned off. Administrators list, stop and delete any workflow under /api/chats/admin/workflows. POST /api/chats starts a chat with a model; PATCH /api/chats/{id} {title, model, settings} renames it (1 to 80 characters), moves it to another model (history stays) or sets its settings {system_prompt, temperature, top_p, top_k, reasoning_effort, context_size}, which apply from the next turn (a new title or model needs an idle chat: 409 otherwise). POST .../{id}/regenerate answers the last message again, POST .../{id}/resume goes on from where a failed or interrupted turn stopped (nothing is removed; started is false when the chat is not at such a turn; a chat with will_resume true is resumed by the server, which is started with --chats-auto-resume), POST .../{id}/messages/{seq}/edit {text} replaces one of your messages and runs again from it (later lines are removed), POST .../{id}/fork {from_seq, title} copies a chat up to a line into a new chat, a line with role addon is a message an add-on posted (addon {id, actions, open, answered}) and POST .../{id}/addon-actions {token} chooses one of its actions from your own browser session only (409 action_gone once answered or expired), GET /api/chats/search?q= finds your messages and chat titles in all your chats (every word of q must match; filters agent, origin, role, since and until; group=message lists every matching line; a hit has seq, role, at, a snippet and highlights; indexing says older chats are still being added to the index), GET .../{id}/export?format=markdown|json returns a chat as a file and POST /api/chats/import {chat, model} stores a JSON export as a new chat. Events also carry usage {used, limit, completion, tokens_per_second, model, node, prompt_ms} after each model request, for a context meter (node only when the server exposes the node header, prompt_ms only when the backend reports timings). Sub-agents: GET /api/chats/{id}/agents lists the sub-agent runs of a chat with running, last_turn and the background limit (from the shared store), GET .../{id}/agents/{agent_id}/messages reads one run's transcript and POST .../{id}/agents/{agent_id}/stop stops it; sub_agent_started and sub_agent_done events mark them in the parent's stream. A run of a saved agent that the server keeps as a job also has handover {code, state, requests: [{code, kind question|approval|web, text, status, expires}]} and sends handover events when it changes: POST .../agents/{agent_id}/answer {request, text} answers a question, and POST .../agents/{agent_id}/approve {request, approve} approves or denies a change, only from your own browser session with X-LocalAI-Confirm equal to the request code; both answer 409 when the request is closed. A chat that PUT .../{id}/builtins {on: [\"saved_agents\"]} switched on (off by default; needs the agents feature and the chats_saved_agents setting) also gets list_agents and the agent argument of spawn_agent (a saved agent's id or name): the sub-agent then runs with that agent's instructions, model and grants. A chat that PUT .../{id}/builtins {on: [\"history\"]} switched on (off by default) also gets search_chats and read_chat, read-only tools over your earlier chats (never another user's, private, messaging, trigger, job or sub-agent chats; results are wrapped as untrusted text; a saved agent needs the grant history.read, and an agent that works in a folder reads only its own chats). POST .../{id}/messages sends a message: with no turn running it starts one; with a turn running it waits (started false, pending_id) and reaches the model, together with any others and in order, at the model's next request. GET .../{id} lists the waiting messages; PATCH and DELETE .../{id}/pending/{pid} edit or cancel one until it is delivered (409 after). POST .../{id}/pending/{pid}/hold answers {hold, expires_in, message} and keeps that message and the ones after it from the model during an edit: PATCH with {text, hold} saves and ends it, DELETE .../hold?hold= ends it, POST {hold} renews it, and it lapses by itself. After a stop or a failed turn the waiting messages stay; POST .../{id}/send-now starts a turn from them and POST .../{id}/stop ends a running turn. When the chat's agent already has as many runs going as it may (its runs_at_once, or the server limit chats_agent_runs_at_once), a send answers waiting: true and the chat waits in line (GET /api/chats/{id} has a waiting object with place, since, going, limit and scope); POST .../{id}/stop-waiting leaves the line, at most 10 runs wait for one agent (429 agent_queue_full beyond that) and a wait lapses after 30 minutes. Goals: PUT .../{id}/goal {text} sets a goal for the chat (it replaces the one it had, returned as replaced) and starts a turn on it when none runs; while the goal is active every turn's prompt carries it, the model gets goal_done {summary} and goal_blocked {reason}, and when a turn ends by itself the server starts the next one, until the goal is done or blocked, you stop it (POST .../{id}/stop pauses the goal), or chats_goal_max_turns (20 by default) automatic turns or chats_goal_max_steps (400) model steps pause it. Your messages still steer it: they go first. GET .../{id}/goal reads it {text, state active|paused|done|blocked, paused_by user|turn_limit|step_limit|error|interrupted, note, turns, max_turns, steps, max_steps}, DELETE .../{id}/goal clears it and POST .../{id}/goal/resume resumes a paused or blocked one with new counts; GET and PUT /api/chats/{id}/dock read and replace the dock, the panel of pages the interface shows beside the chat {open, tabs [{page, folder}] (at most 6), active, width (0 or 320 to 4096 px)}, stored with the chat; the model opens a page of your home in it with its open_page tool; GET .../{id} carries it as goal, a goal event says it changed, and the transcript has goal lines (role goal, goal_event set|replaced|continue|paused|resumed|done|blocked|cleared). A chat that a trigger, a connector, a job or a page started, and a sub-agent run, cannot have a goal. A turn whose tool loop reaches the step limit (the runtime setting chats_max_iterations, 40 by default, or the model's agent.max_iterations) ends with last_turn paused after a paused event {steps}: the model answered from what it had, and a new message (for example \"Continue\") goes on. GET .../{id}/messages reads the transcript (a user line has text, the words typed, and attachments [{path, name, size, mime, version, missing}], the files it carried, with path inside your home for the files API; a waiting message has the same two fields; the model still gets the paths of the files with the message) and GET .../{id}/events streams live server-sent events, so read the transcript first. A chat is named after its first message. A conversation belongs to its user; another user's id is always 404. POST /api/chats/import/browser takes the chats the old chat page kept in the browser (the value of localStorage localai_chats_data) and stores them as yours; a chat that is there already is skipped. Needs the chats feature, which is on by default. Saved agents need the agents feature, triggers the triggers feature and connectors the connectors feature; all three are off by default for a user and an administrator grants them (an administrator has them all). The server can switch the chats off (LOCALAI_DISABLE_CHATS: every /api/chats path then answers 404 chats_off), and the triggers or the connectors alone (LOCALAI_DISABLE_TRIGGERS, LOCALAI_DISABLE_CONNECTORS: their routes answer 409 triggers_off or connectors_off); GET /api/features says what runs. Your files: GET /api/chats/files?path= lists a folder of your workspace (paths are inside your home, \"/\"), GET and PUT /api/chats/files/content?path= download and upload a file (a second upload that does not name the version it started from keeps both files and reports conflict_of), POST .../files/folders and .../files/move create and rename, DELETE .../files?path= moves to the Trash, GET .../files/trash/count counts visible deletion revisions, .../trash/entries?before=&limit= pages them newest first (next_cursor is null at the end), .../trash/preview optionally takes rev to size one deletion rather than the whole Trash. The legacy GET .../files/trash lists deletions (each with files, folders and bytes, and totals for the whole Trash) and POST .../files/undo {rev} restores one, DELETE .../files/trash empties the Trash for good and DELETE .../files/trash/{rev} deletes one entry for good (neither can be undone; they touch only your own Trash and the agent tools never do this), GET .../files/history lists changes, GET .../files/search?q= searches names, text files and the text of PDF, Word, Excel and PowerPoint files (a document hit has document, page, sheet or slide; indexing counts documents still being read), and GET .../files/preview?path= reads a .xlsx, .xlsm, .csv, .tsv, .docx or .pptx file of up to 20 MiB for a preview (kind table: sheets of at most 200 rows by 30 columns with total_rows and total_cols; kind document: headings, list items, paragraphs and tables {type table, rows}; kind slides: titles, text and notes; 415 for another type). You share a folder of your own home (not the home, LocalAI/ or Chats/) from your browser session only, never with a key, a tool or an MCP client: GET .../files/shares lists your shared folders (sharing false in local-owner mode), POST .../files/shares {path} finds a folder's id, and GET .../files/shares/{id}/grants, PUT and DELETE .../grants/{principal} {role read|write} and GET .../files/shares/{id}/users?q= list, set and revoke grants to an account ID or @everyone and search accounts (same-origin fetch, X-LocalAI-Confirm equal to the folder id); a revoke or lowering holds from the grantee's next file call and stops their running chats that hold the folder; the grantee finds it in GET /api/chats/shared-folders with the owner's name and no path. POST .../{id}/messages also takes multipart/form-data (text and files) to attach files (with a turn running the files are saved at once and the message waits with their paths): images go to a vision model inside the message (image_url parts; other models get the path and describe_image), videos to a model that takes video, and the text of PDF, Word, Excel, PowerPoint and EPUB files is added to the message (the model reads the rest with read_document). Skills: GET /api/chats/skills?chat= lists the skills of the five layers (folder, personal, shared, addon, builtin; an addon skill names its add-on in addon and addon_title) with enabled and shadowed, POST creates one {layer personal|shared, name, description, body} (shared needs an administrator), GET PUT DELETE .../skills/{layer}/{name} read, change and delete (to the Trash), PUT /api/chats/{id}/skills {off} switches skills off for one chat, POST /api/chats/skills/import (multipart, file = a zip in the Agent Skills format, one skill or one folder per skill) stores skills in your personal layer without running anything (409 for a name you have, 400 for a built-in name; new is true until a chat uses the skill), GET /api/chats/skills/personal/{name}/export downloads one as a zip. Well-known files: GET and PUT /api/chats/wellknown/{name} (persona, user, shortcuts, setups, defaults, home, ui, or widget-data with ?path=) read and change the files of your home that set the assistant's persona, your profile, the composer shortcuts, the saved setups of a new chat, the Home widgets and the look. A read is validated against the JSON Schema at .../wellknown/{name}/schema and falls back to the last valid version (fallback, errors); a write {values, replace} merges the keys it sends (null removes one), takes the version you read in If-Match (409 with current when the file changed) and is refused with errors when the result is invalid; POST .../wellknown/{name}/revert restores the previous valid version as a new change, or the version {rev} that GET .../wellknown/{name}/versions lists (newest first, with who wrote it and in which chat). A checkpoint line of a transcript carries rev, the change set of the turn, and lists the paths it changed. Add-ons: GET /api/chats/{id}/addons lists the add-ons whose tools you may use, each with its switch for that chat, and PUT /api/chats/{id}/addons {off: [ids]} switches the tools of add-ons off for one chat. An add-on whose tools run with the token of one of your tool_list [{name, kind read|write}] names the tools of the add-on, and resources {noun, noun_plural, language} is set when its manifest scopes its resources per agent: GET /api/chats/agents/addons/{addon}/resources lists the resources you can give an agent {items [{id, name, role}], noun, noun_plural, truncated}, and the agent field resources {addon: [{id, mode read|write}]} names the ones a chat of the agent may use (an add-on of that kind with no entry gives the agent none; a write without the field keeps the stored list; an export never carries it). The host refuses a tool call on a resource outside the list (code resource_not_in_agent_list), a change on a read resource (resource_read_only_for_agent), and the resource list and the selection show the agent nothing outside it. connections (credentialed: true) lists connections [{id, name, handle}], enabled_connections (the binding IDs this chat may use), connection_by (chat, agent, binding or only) and needs_connection; the host never picks connections for you: with one it is enabled, with several PUT /api/chats/{id}/connections {addon, connections: [binding ids]} sets the set (an empty list clears it, and choosing switches the add-on on), and until then the tools are not offered to the model. With two or more enabled, every tool of the add-on takes a required connection argument, an enum of the handles of the enabled connections, and a call without it or with another name is answered with a sentence that lists the allowed names; with one enabled the argument is not offered. A connection name must be unique among your credential-only connections of an add-on (400 otherwise). An agent can name a set per add-on (connections {addon: [binding ids]} on the agent); a chat of that agent cannot change it (400). A single binding id string is read as a set of one. GET /api/chats/draft/addons takes connections=addon:binding,... (repeat an add-on for each binding) and POST /api/chats takes switches.connections. Commands: a chat runs commands with bash, served by an add-on that runs commands (isolated) or, when no add-on serves it, by the built-in bash directly on this machine with no isolation and with its network; the add-on list says which (commands_provider, commands_isolation, commands_consent, commands_fallback). With chats_host_exec ask, each command waits: a host_exec_consent event carries {ids: [id], text: command} and POST /api/chats/{id}/host-exec/consent {id, decision: once|deny} answers it (once needs an administrator). Administrators: GET /api/chats/admin/tools lists the built-in tools an add-on may replace (Settings > Tools; change them with POST /api/settings chats_host_exec and chats_tool_providers) and GET /api/chats/admin/host-exec/events?limit= reads the audit of the commands run on this machine. Network of the isolated commands: the guest has no network device and reaches HTTP and HTTPS only through a proxy that asks the server about each connection. GET /api/chats/{id}/egress returns {preset, ceiling, effective, applies, applies_reason, addon, registries, rules, cards} (applies is false when commands run on this machine, which has the server's network; addon is the add-on that runs the commands and draws the chat's network controls), PUT .../{id}/egress {preset: off|registries|all} sets the chat's preset (400 egress_above_ceiling above the administrator's chats_egress_ceiling), PUT .../{id}/egress/destination-denials/{host}/{port}?provider={addon_id} blocks an administrator-granted destination in this chat, DELETE on the same path removes only that destination block, DELETE .../{id}/egress/rules/{host}/{port} removes an allow or deny rule, an egress_consent event {ids: [card id], text: host:port} asks for a host the chat does not allow (the command waits up to 60 seconds) and POST .../{id}/egress/consent {id, decision: once|chat|deny} answers it (allowing a host inside your network needs an administrator), and egress_card events say that the chat's network changed. Administrators: GET /api/chats/admin/egress reads the chats_egress_* settings in force, the registries and the counts of the last 24 hours, and GET /api/chats/admin/egress/events?limit=&user=&chat=&verdict=&host= reads the audit. Saved agents: POST .../agents/{id}/pause and /resume (owner only) stop and allow new runs; a refused run is 409 with error type agent_paused, and a write of the agent never changes paused. GET and POST /api/chats/agents, GET PUT DELETE .../agents/{id}: an agent is {name, description, instructions, model, mcp_servers, addons, collections, skills, network, folder}; folder {path, mode read|write} gives it one folder of your files (\"/\" is all of them; not LocalAI, Chats or a shared folder; 400 otherwise), kept by the folder itself so a rename or move is followed, shown back as {path, name, mode, state ok|missing|unset}; a write without folder keeps it and folder {path: \"\"} clears it; network (off, registries or all; off by default) is the network of the isolated commands of its trigger and connector runs, capped by chats_egress_ceiling, which never show a card; the lists are exact grants (an empty list grants nothing) and a chat gets only what you may use at that moment. POST /api/chats {agent_id} starts a chat with one of yours or one shared with you (the agent's model replaces model when it has one). With accounts, POST .../agents/{id}/share gives the ID of your agent in the sharing API (kind agent, roles use and viewer; see the sharing instructions), GET .../agents/{id}/references lists what your agent uses and how each thing can be shared, and GET .../agents/{id}/needs lists, for an agent you may use, what it needs and its state for you; a chat with an agent shared with you runs as you, starts with no wider network than your own default and with none of its opt-in tool groups, and gets 409 agent_not_shared once the owner stops sharing it. GET .../agents/{id}/export returns the definition as a JSON file (version 1, kind localai-agent; version 2 with folder {path, mode} for an agent with a folder, which a server that knows only version 1 refuses), POST .../agents/import takes that file (JSON body or multipart file field) and saves a new agent (a taken name gets a number, an unavailable model is dropped, a folder you do not have leaves the agent unset until you choose one; warnings say so), GET .../agents/templates lists starter agents and POST .../agents/templates/{id}/create saves one, GET .../agents/{id}/runs lists the chats that ran with the agent (yours, trigger runs, connector runs) with last_turn and counts. Inbox and browser push: see the notifications area (GET /api/notifications); the paths under /api/chats/notifications and /api/chats/push still answer while the chats are on. Opening a chat (GET /api/chats/{id}) marks its notifications read. Triggers: GET and POST /api/chats/triggers, GET PUT DELETE .../triggers/{id}, POST .../{id}/run (start now), .../{id}/enable and .../{id}/disable, GET .../{id}/runs, GET .../triggers/preview?when=&tz= (next times of a schedule), GET .../triggers/destinations?agent_id=&trigger= (your connections and the channels you approved, as places for reports). A trigger is {name, prompt, kind schedule|file, schedule + time_zone, or folder + quiet_seconds, daily_cap, enabled, agent_id, model, source_chat_id, delivery {target inbox|channel|origin, connection, channel, mode}} (leave delivery out on PUT to keep where it reports): it starts a chat as you by itself, on a schedule (\"daily 08:00\", \"weekdays 09:30\", \"weekly mon,thu 09:30\", \"monthly 15 08:00\", \"once 2026-12-24 18:00\" or five cron fields) or when a file arrives in the folder; a chat it starts has origin trigger. A trigger also has plan {reads, writes, widget} (what a run reads, the file it rewrites and the Home widget that shows it), cost {estimated_tokens, average_tokens, runs, max_runs_per_day, remote} and last_done, and each run its tokens; acts (act.files, act.addons, act.addons:<id>, act.send, act.spend: what a run may do with nobody present, within its agent's grants; a run without any only reads) is set in the body of a create or replace (left out keeps it, [] clears it) and read back with acts_held, read_only and read_only_why (binding is the connection that made the trigger without asking, which bounds its acts); a file trigger waits min_gap_seconds (60 by default) after a run before a file that changed again starts another. The four trigger tools (propose_trigger, list_triggers, update_trigger, delete_trigger) are the built-in tool group triggers: on in a chat a person starts, switched together with PUT .../{id}/builtins {off: [\"triggers\"]}, listed in GET .../{id}/tools and GET .../draft/tools with usable and reason (not usable in a run a trigger or connector started, for a user without the triggers feature; not listed when the server runs no triggers), and never given to a sub-agent. GET /api/chats/automations is the one list of triggers with how each starts (schedule, file, webhook, watch or event), what it does and its status. A workflow (/api/chats/workflows) asks a person before a step that sends or deletes, and an agent step before each such call: GET /api/chats/approvals lists the requests that wait for the caller (their own, and those of projects shared with them for writing; read access sees and cannot answer), POST /api/chats/approvals/{id}/approve {edited} and .../reject answer one, and the first answer counts (409 approval_answered after it). approvals_off says an administrator turned the approvals off (setting automations_skip_approvals). An event trigger also takes conditions (up to 16 typed tests {path, type, op, value, ignore_case}; op matches is an RE2 pattern), fields (the data a webhook sends: {path, type, required}) and, on create or POST .../triggers/{id}/secret, a secret from the sender (16 to 255 characters). The source webhook takes any call to the hook. POST .../triggers/{id}/sample keeps the next call as a test request that starts no run; GET reads it and DELETE forgets it. A model can propose a trigger in a chat (propose_trigger; a schedule trigger runs at most once every 5 minutes); GET .../triggers/proposals?chat= lists them, PUT .../triggers/proposals/{id} edits one (it stays a proposal), POST .../triggers/proposals/{id}/confirm {time_zone} turns one into a trigger that is on, DELETE dismisses it (the answer is kept: GET .../triggers/proposals/{id} returns {state pending|accepted|declined|undone, trigger, answered_at, can_undo, undo_blocked}, POST .../undo takes an accepted one back unless the trigger ran or was edited since (409 says why) and POST .../reopen restores a declined or undone one); the chat carries a proposal as a card {kind trigger_proposal, id} on the tool line (tool_end event and transcript) and as a trigger_proposed event. A model can also ask to change a trigger of yours (list_triggers gives each a ref; update_trigger edits, pauses or resumes, delete_trigger deletes): an edit or a delete waits for you, and a pause or a resume applies at once; the chat carries it as a card {kind trigger_change, id}. GET .../triggers/changes/{id} returns {id, op update|delete|pause|resume, state pending|applied|dismissed|undone, trigger_id, before, after, fields, answered_at, stale, can_undo, undo_blocked, last_run}, POST .../changes/{id}/apply makes it (409 when the trigger changed since), DELETE dismisses it and POST .../changes/{id}/undo puts the trigger back as it was, for a day after it applied (a deleted trigger comes back with its id, without its run history). Proposed changes: a model asks to change your memory or an agent profile with propose_change {kind memory|profile, scope user|agent|channel, target, content, summary} (in the built-in tool group changes; revert_change {id} undoes an applied one). Nothing is written until you confirm. GET /api/chats/changes?status= lists the proposals (id, kind, scope, target, summary, content, source {kind, id, chat}, status pending|applied|dismissed|expired|reverted|stale, rev), GET .../changes/{id} reads one, POST .../changes/{id}/confirm writes it as one change set, or with a body {content} your own text in its place (409 when the file changed since, the proposal expired after 24 hours or it was answered), POST .../changes/{id}/dismiss answers no, POST .../changes/{id}/undo restores the file (409 when it was edited since) and GET .../changes/audit lists who proposed, confirmed or reverted what, with a hash and never the text. GET /api/chats/context-files lists the notes the host puts in the prompt (limits, and groups of {source, scope, key, max_bytes, max_lines, files}) for the Memory tab of Your settings; it only reads. Memory is built in: GET and PUT /api/chats/memory read and set {enabled, save_mode} (memory On or Off for all your chats and agents; save_mode ask, auto or never), GET /api/chats/memory/export?scope=&key= downloads the notes as a zip (the export of the add-on that serves memory, when you picked one), DELETE /api/chats/memory?scope=&key= asks that add-on to forget notes, and a chat is private (it neither reads nor saves memory) while its memory group is switched off with PUT .../{id}/builtins {off: [\"memory\"]}; GET .../{id}/tools has memory {on, code, blocked_by, fix} that says which level turned memory off. Memory is the first provider slot: a job the host does itself and lets an add-on do in its place. GET /api/chats/providers lists the slots with the built-in provider, every installed add-on that declares the slot in capabilities.provides, and off, with the choice in force (resolution {selected, active, off, code, addon_id}); GET .../providers/{slot} reads one and PUT .../providers/{slot} {provider: builtin|off|<add-on id>} picks one (400 for a provider the slot does not list, 409 for an add-on that cannot serve now). Only the add-on you picked has its files, skills and role tools in your chats; if it stops, is disabled or is removed, the slot is off with resolution.code provider_unavailable (and memory.code memory_provider_unavailable in GET .../{id}/tools) until you pick again, and never moves to the built-in provider by itself. Off sends nothing to the prompt and offers no note tool, and your notes stay. At most 10 proposals wait per user and 5 are made per hour per agent. A chat that runs a saved agent cannot propose until the agent is granted it: the agent's builtins list holds memory.write, profile.write, skills.write, pages.write or dashboard.write (GET /api/chats/agents/builtin-grants lists every grant with title, description and sensitive; none is on by default). propose_change also takes kind skill (a SKILL.md; a skill with locked: true in its frontmatter is refused), page (target is the page name, files is {path: text} with an index.html) dashboard (the full home.json, checked against its schema) and knowledge (target is the name of a collection from list_collections, scope user, content is the text, at most 64 KiB; grant knowledge.write; it is never saved at once: the owner always confirms it, and undo removes the entry). Conversion: at start the server converts the old chat page, agents, tasks, skills and connectors (a connector is listed as dropped; add the bot again in the Connectors page); GET /api/chats/conversion lists what happened to your items (kind, name, status converted|skipped|failed|dropped, reason) and gives an administrator the totals. Converted triggers and connectors are switched off. Connectors: GET /api/chats/connectors/kinds lists the platforms that an installed add-on serves (each kind comes with the add-on that serves it), GET and POST /api/chats/connectors, GET PUT DELETE .../connectors/{id}, POST .../{id}/enable, .../disable and .../test (asks the platform who the bot is), GET .../{id}/senders (who wrote to the bot) and POST .../{id}/senders/{sender}/allow. POST .../{id}/pairing makes a one-use pairing code (valid ten minutes) that you send as a direct message to the bot from an allowlisted account to pair it (a pairing lasts 90 days, at most three senders), and DELETE .../{id}/paired/{sender} ends one. PUT .../{id}/paired/{sender} {me: true} marks a paired sender as your own account (paired[].me, off by default): later it can hand work to your other agents from that chat, so set it only when the person who owns the binding asks for it. A binding also has caps (the capabilities you enabled, from a closed list), grants [{role, caps}] (roles that the kind declares in roles and permissions of the kinds list; never a sensitive capability) and paired. A binding is {kind (the platform, telegram when empty; set at create only), name, token (write-only, sealed, never returned; has_token says it is stored), agent_id (required: an agent of yours that names a model), enabled, accept_any, allow [chat IDs, user IDs or @usernames], notify_chat}: a person who messages the bot talks to that agent in a conversation of their own, as you, with only the agent's grants. The allowlist is empty at first, so nobody is accepted; a sender who is not accepted is ignored and logged. accept_any lets anyone who can message the bot use the agent; the create or update that turns it on must also send confirm_accept_any: \"accept any message\" (else 400). Files and skills answer 409 with the reason when the server has no data path. Administrators: GET /api/chats/admin/agents, .../admin/triggers and .../admin/connectors list what every user has, each with its owner and never a token or instructions; GET .../admin/triggers/{id}/runs lists the runs of a trigger, POST .../admin/triggers/{id}/disable and .../admin/connectors/{id}/disable switch one off, and DELETE .../admin/agents/{id}, .../admin/triggers/{id} and .../admin/connectors/{id} remove one. No MCP tool maps to these routes: they are the user's own chat and files, not administration. A connector binding with auth_kind oauth2 gets its credential from a login at the service, not a token: POST /api/chats/connectors/{id}/oauth/start {scopes, return_to} returns authorize_url and sets an HttpOnly cookie for the browser, the service sends the browser to GET /api/chats/connectors/oauth/callback (the one redirect URI of every add-on, built from LOCALAI_BASE_URL or a trusted proxy), which answers 303 to return_to with oauth=ok, denied or error and a class, and POST .../oauth/disconnect {revoked} ends the login; the binding's oauth object has the state (connected, reconnect_needed, not_connected, needs_approval), never a token. An administrator first saves the add-on's client with PUT /api/chats/admin/oauth-clients/{addonId} {client_id, client_secret, descriptor_digest}, which approves the login the add-on declares (409 with current_digest when it changed); GET returns it without the secret. No MCP tool maps to the OAuth routes: a secret must not pass through a chat. GET POST /api/chats/mcp-connectors, GET PUT DELETE /api/chats/mcp-connectors/{id} and POST .../enable, .../disable, .../test manage your MCP connectors: MCP servers you define (transport http, or stdio for administrators outside distributed mode), stored per user, with token, headers and env sealed and never returned; a test answers 200 with ok and the tool names or the error. POST /api/chats/mcp-connectors/discover with {url} previews anonymous access, MCP capabilities and advertised OAuth settings (issuer, registration methods, scopes and refresh support) without saving a connector or registering a client. For loopback_callback with OAuth, open the start URL in another tab and POST {callback_url} to .../{id}/oauth/complete from the original browser. Never send a callback through chat. Add ?detect_oauth=true to check for oauth_available after an anonymous authentication failure. Addresses on private networks are refused at connect time unless an administrator sets mcp_connectors_allow_private. A chat with no agent gets your enabled connectors except those with agents_only (offered only to the saved agents that name them, and not listed in the tools of a chat with no agent); a saved agent names one as connector:<id> in mcp_servers. GET /api/chats/{id}/tools lists the built-in tool groups, add-ons, model MCP servers and connectors of a chat with their switches. The built-in groups are on until PUT /api/chats/{id}/builtins {off: [...]} switches them off for that chat: shell (bash, whoever serves it; commands then says switched_off), web, files (the file tools and read_document), media (describe_image and transcribe_audio), collections, subagents (spawn_agent), triggers and memory; load_skill and the goal and loop tools have no switch, and a sub-agent follows its parent's switches; PUT /api/chats/{id}/mcp {off: [server name or connector:<id>]} switches MCP servers and connectors off for that chat. GET /api/chats/{id}/mcp/prompts and .../mcp/resources list the prompts and resources of the servers the chat can use now; POST .../mcp/prompts {server, name, arguments} and POST .../mcp/resources/read {server, uri} return their text (403 mcp_refused for a server the chat cannot use); POST .../{id}/messages takes context: [{server, name, arguments} or {server, uri}] to add them to a message. MCP Apps: a tool that declares an interactive page (_meta.ui.resourceUri) gives its tool_end event and its transcript line an app {server, tool, resource_uri, visibility}; the transcript line also holds the call input and result. GET /api/chats/{id}/mcp-apps/resource?server=&uri= reads the ui:// page (html, mime_type, meta with csp, permissions and prefersBorder) for a server the chat may use now and a resource a tool of that server declares, and POST /api/chats/{id}/mcp-apps/call {server, tool, arguments} runs a tool of the same server whose visibility includes app, for the page to call; both answer 403 mcp_app_refused for anything else and need the MCP feature. Loops repeat a prompt inside a chat: POST .../{id}/loops {interval, prompt} starts one (interval such as 5m, at least chats_loop_min_interval; empty for a self-paced loop whose model calls schedule_next or loop_done after each run), GET .../{id}/loops lists them (also the loops field of GET /api/chats/{id}), PUT .../{id}/loops/{loopId} {state: paused|active} pauses, resumes or confirms one (the first loop of a chat is pending until confirmed), DELETE .../{id}/loops/{loopId} or DELETE .../{id}/loops stops them; a loops event tells other tabs, and a user line a loop sent carries loop {id, run}. GET .../{id}/loops and GET /api/chats/{id} also give jobs: the background jobs the model started with its job tool in the chat and its sub-agents {id, label, chat, agent, provider (builtin or the add-on id), state (starting, running, ending, exited, killed, failed, lost), end, exit, started, ended, last_output, bytes}, running first; never the command, the output or the node. POST /api/chats/{id}/jobs/{job}/kill stops one (term, then kill after 10 seconds; its end reads stopped) and answers the job as it stands; 409 when it has ended already. Projects group chats around a folder: GET and POST /api/chats/projects list and create (POST {name, description, defaults}) the projects of the user, GET, PATCH and DELETE /api/chats/projects/{id} read, change and delete one (PATCH keeps a field that is left out), POST .../{id}/archive and .../{id}/restore archive and restore it, GET .../{id}/memory gives the memory index and its topic files and PUT .../{id}/memory/{file} {content} writes one file (a name such as food.md, at most 16 KiB), GET .../{id}/chats lists the chats in it, PUT /api/chats/{id}/project {project_id} puts a chat in a project (an empty id takes it out) and PUT /api/chats/{id}/projects {project_ids} sets the other projects the chat reads from. A project is a folder under Projects/ in the files of the user, so another user's project is 404; defaults {skills, addons, connectors, mcp_servers, collections} apply to new chats, a non-empty list meaning only those are on and an empty list no override; 409 projects_off when projects are not available. A loop runs in its own chat and as often as every minute; a trigger starts a new chat at most once an hour. GET /api/chats/{id}/trace gives the owner of a chat what its turns sent to the model (tool schemas, messages and replies), recorded only while the setting chat_trace_capture is on."},
	{Name: "notifications", Description: "The notification center: your inbox, its live stream and browser push, with the chats on or off", Tags: []string{"notifications"}, Intro: "GET /api/notifications?unread=1 lists your inbox: backend updates, finished operations, the runs of your triggers and connectors, and the notifications of add-ons you allowed (kind run_ended, run_failed or needs_attention; source says what sent it; source addon carries params {addon, name}, named by the server) with the unread count, GET /api/notifications/count counts them, POST /api/notifications/read {ids} or {all: true} marks them read, DELETE /api/notifications {ids} removes some, or {all: true} empties your inbox ({all: true, read_only: true} removes only the read ones; the answer has deleted and the unread count left), the list also gives total (everything kept, since limit, at most 500, can cut the list), and GET /api/notifications/events streams new ones as server-sent events plus a notifications_changed event when notifications were read or deleted (from any tab or frontend), after which a client reads the list again. A user only ever reaches their own notifications. The inbox works with the chats on or off (GET /api/features has notifications: true when it runs). The same routes also answer under /api/chats/notifications while the chats are on. Browser push: GET /api/notifications/push/key returns the server's VAPID public key, POST /api/notifications/push/subscribe takes a browser PushSubscription {endpoint, keys: {p256dh, auth}} (an https endpoint on a public address) and DELETE .../push/subscribe {endpoint} removes it; a notification is then pushed with its title and link only. These answer 409 push_off when the server keeps nothing across a restart (no database and no data path)."},
	{Name: "pages", Description: "Pages: HTML pages in your workspace that the UI shows in a sandboxed frame", Tags: []string{"pages"}, Intro: "A page is the folder pages/<name>/ of your home (name ^[a-z0-9][a-z0-9-]{0,63}$) with an index.html, an optional page.json {title, icon, description, widget: {size small|medium|large, title}} and its data files; a page with a widget block can be a tile on Home (a widget {type: page, page: <name>, folder?: <folder_id>} in LocalAI/home.json, at most 3), where it runs with localai.page.mode \"widget\". GET /api/chats/pages lists them (source own, author you or assistant, updated_at, updated_by); GET /api/chats/pages/{name} returns the page with its HTML (at most 1 MiB). The bridge of a page: GET /api/chats/pages/{name}/files?dir=, GET and PUT /api/chats/pages/{name}/file (text files of at most 1 MiB, paths relative to the page's folder; a page writes data files only, code and document files such as .js, .css, .html, index and page.json are refused with 403; writes are rate limited; GET .../file?path=&encoding=base64 reads an image of the folder as base64, which the UI puts into the page), POST /api/chats/pages/{name}/chat {text, chat_id, model} to put a message in a chat after the person confirmed it, and POST /api/chats/pages/{name}/errors {message, stack, line, column, count} to record an error that the page's script threw (the UI of the owner's own page sends it; the assistant reads them with its page_errors tool, never in the chat on their own). GET /api/chats/page-starters and POST /api/chats/page-starters/{id}/copy copy a starter page. Write a page with the files API or from a chat. Shared pages: GET /api/chats/shared-pages lists the pages of the folders an administrator shared with you and the pages that other people shared from their own homes (user_shared, role view|use|edit, owner_name, turned_off; no administrator checked a user_shared page, and it never runs on Home or in a slot by itself) (folder, folder_id, author_name, hash, code_files, consent none, allowed or changed; the hash covers index.html, page.json and code_files, the scripts, style sheets and modules the page names, so a change to any of them asks again; enabled false when an administrator turned shared pages off). GET /api/chats/shared-pages/{folder_id}/{name} returns one with its HTML and your consent; PUT .../consent {hash, once} allows that version (once gives a visit token), DELETE .../consent revokes it. The bridge of a shared page is .../files, .../file and .../chat as for your own pages, each with the header X-LocalAI-Page-Hash (the version that runs) and X-LocalAI-Page-Visit for a visit allowed once; without a consent it answers 403 page_not_allowed, a read of a file of code by a frame of an older version answers 409, and a read-only grant cannot write (role view). A page asks to call models and agents in the grants block of page.json ([{kind model|agent|chat, id, mode viewer|author, limits {rate_per_minute, daily_tokens}}]; no grants, no access; author mode runs as the page's author, only after the author published it for the current version of the page). GET /api/chats/pages/{name}/grants lists what the page declares and what the author published, PUT /api/chats/pages/{name}/grants/published {kind, id, limits, hash} publishes it and DELETE /api/chats/pages/{name}/grants/published/{kind}/{id} takes it back, from the author's own browser session only, never a tool; the assistant proposes the same with propose_change kind page_grant, which the owner confirms. A person shares one of their own pages from their own browser session only, never a tool: GET and PUT /api/chats/pages/{name}/shares {principal, role}, DELETE /api/chats/pages/{name}/shares/{principal} and GET /api/chats/pages/shares/search?q= (the user picker); role use lets the grantee save data files through the page, edit also lets them change its code and is for named accounts only. Needs the chats and pages features (pages is off by default for users who are not administrators)."},
	{Name: "addons", Description: "Owner-routed addon lifecycle and response relays", Tags: []string{"Addons"}, Intro: "POST /api/addons/dispatch submits typed lifecycle operations or reads actor-bound operation-status. POST /api/addons/relay serves status and coarse lifecycle progress on the receiving frontend. Named authentication and the addons feature are required; lifecycle operations require administration. Preserve operationId after outcome_unknown and poll status, never submit a new mutation. An add-on that refuses a request as invalid answers 400 invalid_request from every route, never an outage: nothing was applied, so correct the request instead of repeating it. Resource and output routes deny access until host admission and resolution providers are installed. Data and schema mutations are stored proposals: POST /api/addons/proposals previews and stores one (nothing is applied), GET /api/addons/proposals/{id} reads it, GET /api/addons/proposals?state=pending lists the caller's own pending proposals (newest first, at most 32; where a proposal made through the OpenAI-compatible chat route, an API client or an MCP session waits for the proposer's own browser session; the chats of /api/chats, their agents and their triggers apply a change at once because turning the add-on on for the chat is the consent, and are not proposals), POST .../cancel withdraws one and POST .../reconcile resolves an unknown outcome by receipt lookup, and when no receipt can be found POST .../resolve lets the resource owner's own browser session abandon it with a reason (same confirmation-surface rules as confirm; nothing is applied again). The owner role finds what to resolve with GET /api/addons/resources/{resourceId}/proposals?state=unresolved (same rules, X-LocalAI-Confirm equals the resource ID): it lists the proposal ID, proposer, effects, digest and age of every unresolved proposal on the resource, never its arguments. A write blocked by an unresolved outcome is denied (403) and, for the owner role only, names it as outcome_blocked with blockedBy. POST .../confirm applies exactly the stored operation once and is accepted only from the proposer's own browser session (same-origin fetch, X-LocalAI-Confirm header equal to the proposal ID, digest of what was shown); API keys, MCP sessions and tool or agent calls can propose but never confirm, and no MCP tool maps to confirm. Sharing and database deletion are never proposals. A read that returns a file result gives private artifact IDs, never addon handles: GET /api/addons/artifacts/{id} returns the transfer state, name, size and expiry, and GET /api/addons/artifacts/{id}/download streams the complete file as an attachment. Only the requesting principal can read or download an artifact, an unknown, foreign or expired ID is the same 403, access to every source resource is checked again at completion and while streaming, and a disabled addon denies downloads until it is enabled again. Only GET /backends/library/updates has an MCP tool, list_backend_library_updates; no MCP tool maps to the other routes. The Apps surface: GET /api/addons/apps lists the installed, enabled addons any caller with the addons feature may use, with title, description, icon URL, version, generation, state (running, starting, failed or stopped; an observation separate from enabled), a main page path only when the manifest declares a valid one, and a bounded tool summary; administrators also see disabled addons and per-app controls. For a caller who holds a share of a resource in an installed, enabled addon that an administrator did not allow them, the list also has blockedShares ({addonId, title, titles, count, owners as display names}), built from the owner's records without calling the add-on and naming no resource. GET /api/addons/apps/{id}/icon?generation=N serves the verified icon of a visible app, and GET /api/addons/apps/{id}/glyph?generation=N its verified glyph (the mark alone on a transparent canvas) under the same rules. POST /api/addons/apps/{id}/start and .../stop are administrator-only, take {operationId, generation} with the generation that was listed, deny a stale generation and keep the lifecycle rules (preserve operationId after outcome_unknown). No MCP tool maps to the Apps routes. The listed ui entry of an app gives the same-origin URLs of its UI code: GET /api/addons/{id}/assets/{digest}/{path} streams one declared file (the entry module or a style sheet) of the current installed package, relayed from the owner, with Cache-Control private, max-age=31536000, immutable and nosniff. The digest is the package sha256 in lower-case hex; a file the manifest does not declare, a traversal, another addon, an older package and a disabled or uninstalled addon are all one 403, never cached. A credential in the URL is never accepted; the browser uses its same-origin session. No MCP tool maps to the asset route. Management (administrators only, through POST /api/addons/dispatch): the reads catalog-search, catalog-details, catalog-sources and addons-installed return catalog entries, one resolved entry, the configured libraries with their last fetch state and the installed addons with verified package facts, health, retained generations and storage; catalog-source-save stores or removes a library by reference only (a secret in place of a reference is denied) and catalog-source-refresh fetches one again; upgrade installs a newer release of an installed addon. Removing a library never touches installed addons. The installed view has an update object computed by the owner's update check (state, candidate version and digest, check and last-success time, reasons, redacted error class); an add-on the owner cannot answer for has none, and a failed check is never up-to-date. No MCP tool maps to these actions. UI-only resource management (never tools; no MCP tool maps to any of it): GET /api/addons/resources?addonId=tables lists the resources the caller owns or that were shared with the caller, with the caller's own role, the display name, the owner's display name for a shared one and, for the owner role only, the number of people it is shared with and the revision. POST /api/addons/resources creates one by the person's own action (operationId makes it idempotent; the arguments are the add-on's create tool arguments), POST .../{resourceId}/rename and .../delete rename and delete it (the owner role only; generation and revision must be the listed ones or the call is 409 stale; delete needs confirm equal to the display name, removes the data and every grant and never uninstalls the add-on), GET .../{resourceId}/grants, PUT/DELETE .../grants/{userId} and GET .../{resourceId}/users?q= list, set (viewer or editor, whole resource) and remove grants and search the people it can be shared with (immutable account ID and display name only; local-owner mode answers 409 sharing_disabled). All of them accept only the owner's own browser session with the X-LocalAI-Confirm header equal to the resource ID (the operation ID for a creation); API keys are refused. POST .../{resourceId}/apply changes the data or the schema by the person's own action with no card, through a write or schema tool the add-on declares ({operationId, generation, revision, tool, arguments} with the revision the caller read; editors write rows, only the owner changes the schema; 409 stale when the generation or revision moved; the same operationId with the same request is one change; reads, creations, rename, delete and undeclared tools are refused). POST .../resources/{resourceId}/changes/{changeId}/undo ({operationId, generation}) undoes one change an add-on tool made at once from a chat, an agent or a trigger, by the change set the add-on kept for it; the change ID is the one the tool result named (undoable true, changeId, undo). It is the person's own action in a browser tab and accepts only the browser session with X-LocalAI-Confirm equal to the resource ID: an API key, an MCP session or a tool call is refused, so a model can never undo work. The role is the one the change needed (editors undo data changes, only the owner role undoes a schema change or a creation). It is applied against the revision the add-on just reported: when the resource changed after the change the answer is 409 stale with the words of what changed and nothing is overwritten. The other refusals are typed: not_found (404), expired (410, after 7 days), already_undone (409) and cannot_undo (409, for example a job that finished); the same operationId with the same change is one undo. GET .../resources/{resourceId}/operations/{operationId}?kind=rename|delete|apply|undo reads the receipt of a rename, a deletion, a change or an undo after outcome_unknown, which carries the original operationId. GET/PUT/DELETE /api/addons/conversations/{conversationId}/selection/{addonId} keep the resource a conversation works on for the authenticated user; a chat tool call that names no resourceId uses it, authorized again by the owner on every call, and with none selected the tool uses the only resource the person has when the add-on lists them and there is exactly one, else answers an error result with code select_resource. Data recovery (administrators only, never tools; no MCP tool maps to any of it): GET /api/addons/{id}/recovery returns the recovery state of an add-on's data (ready, upgrading, restoring, needs-recovery or purging), its backups newest first with size, reason, mode and last verification result, the retention policy and the receipt of the last restore. GET /api/addons/recovery/retained lists the add-ons that are not installed and still have data, backups or data copies, with their size; only the data (hasData) holds back an install from another library, channel or signer. POST /api/addons/recovery/portable/inventory, .../export, .../preview, .../restore and .../handoff move encrypted add-on data between instances. All five require an administrator browser session with X-LocalAI-Confirm matching operationId. POST /api/addons/{id}/recovery/backup makes a verified, consistent backup (the add-on is stopped while its SQLite files are copied with VACUUM INTO, admission is blocked and pending proposals are invalidated; nothing is left behind on failure; 503 insufficient_storage when it does not fit), .../verify reads one completely, .../restore restores one (the add-on must not be running, confirm is the add-on ID, mapping names the account that takes the data of a backup made in local-owner mode, the answer carries warnings and no share is given back that was removed since the backup or whose account is gone; 409 needs_recovery, addon_running, backup_corrupt, incompatible_format, identity_changed, mapping_required or downgrade_unsupported), .../delete-backup removes one (never the only verified copy, 409 sole_recovery_copy) and .../prune applies the retention policy. POST /api/addons/{id}/purge removes retained data by explicit scope (data, backups, recoveryCopies) with confirm equal to the add-on ID, for an add-on that is uninstalled or disabled; it is not a database deletion or an uninstall. Every mutation accepts only the administrator's own browser session (same-origin fetch, X-LocalAI-Confirm equal to the operationId); a repeated operationId returns the recorded result and never runs again; after outcome_unknown read the state and keep the operationId. An upgrade of an add-on that has data is backed up, migrated under exclusive ownership and published only when healthy; a failed migration that changes the data format leaves the add-on in needs-recovery with the previous package and the verified backup retained. Updates (never tools; no MCP tool maps to any of it): GET /api/addons/{id}/update reads the owner's update status of an installed add-on for every caller with the addons feature who may see it (administrators any installed add-on, others an enabled one; the same 403 otherwise). The state is unknown, up-to-date, update-available, incompatible (reasons: platform, host-version, api-version, protocol-version, sdk-version, data-format), check-failed (a redacted error class and lastSuccess, the time the library was last read; never shown as up-to-date) or integrity-error (an immutable version was listed again with another digest; never an update). A moving channel (development, a branch, latest) compares resolved digests, so a changed digest with the same version label is an update; an immutable version selects the highest compatible greater version of the same major. The library and the channel the add-on came from never change by themselves. Callers who are not administrators get the state, versions and times only. The route never uses the network. POST /api/addons/{id}/update/check (administrators, own browser session, X-LocalAI-Confirm equal to the operationId) fetches the library again and returns the status; it is rate limited and answers throttled true when it did not fetch, and it applies nothing. POST /api/addons/{id}/upgrade (administrators, own browser session) is the only request that applies an update: it carries operationId, expectedDigest (the installed package the caller saw) and candidateDigest (the candidate the check resolved), and the owner re-resolves, re-checks compatibility and refuses before it records anything with 409 stale_installed, candidate_changed, incompatible, integrity_error or upgrade_conflict (the same transition under another operationId); 503 check_failed when the library cannot be read. A failure keeps the last good generation or enters the recovery state; the previous installation is never deleted. The apps list marks an app update: update-pending from the owner's cached check only and never reaches a library. Host access (administrators only, never tools; no MCP tool maps to any of it): GET /api/addons/host-grants reads the policy and what each add-on holds (administrator session or API key): the deployment floor (policy file and flags, read-only), the deny rules by source, the blanket approval switch, and per add-on the host operations its verified manifest requests (required and optional) with a plain title, text and risk and whether each is allowed, not_allowed, blocked or unsupported, its source (deployment, install, upgrade, edit or blanket), the grants the manifest no longer requests and an upgrade that waits for approval. POST /api/addons/host-grants/preview {sourceId, addonId, version} stages the release, reads the verified manifest and answers what an install would ask for (held, grantable, blocked by a deny rule, unsupported), the package digest, canInstall, the grants revision and a single-use nonce (five minutes, bound to the credential); it changes no state. Every write accepts only the administrator's own browser session (same-origin fetch; X-LocalAI-Confirm equal to addonId@digest for the install, the add-on ID for an edit or a revoke, blanket for the blanket switch and deny for the deny rules; operationId is optional on all but the install, and the host makes one); an API key, bearer token, MCP session or tool call is refused with 403 not_human_surface, and in a split deployment the receiving frontend forwards that decision to the owner as a signed field and only the owner enforces and stores. POST /api/addons/host-grants/install {operationId, action install|upgrade, sourceId, addonId, version, expectedDigest and candidateDigest for an upgrade, approve {digest, ops, revision, nonce}} installs with the approval: the owner stages the package again and grants only the operations that are approved, declared by that verified manifest, registered by the host and not denied (409 approval_stale for another package or a used or expired nonce, 409 revision_conflict for a changed document, 403 blocked_by_policy when a required operation is denied, 403 approval_required when one is neither held nor approved). The plain dispatch install carries no approval, so an agent that installs cannot grant. PUT /api/addons/host-grants/{addonId} {revision, ops, keep} sets the operations the add-on keeps through the UI (keep names held blanket grants to relabel as the administrator's own); DELETE /api/addons/host-grants/{addonId}?revision= revokes them all; PUT /api/addons/host-grants/deny {revision, deny, dryRun} replaces the UI deny rules (a deny beats every grant; the rules of the file and flags are not editable here), and with dryRun true it answers which add-ons would lose which operations and which would stop, from an administrator without the browser session; PUT /api/addons/host-grants/blanket {revision, mode off|official|any, includeOptional, applyToInstalled, revokeOnOff, confirm} turns the blanket approval on or off: with it on, an install or upgrade grants the operations its verified manifest declares as required (and optional ones with includeOptional) without the dialog, never an undeclared one and never past a deny rule; mode any covers every library the administrator configured, so ANY LIBRARY ENTRY RECEIVES THE OPERATIONS ITS MANIFEST DECLARES with no review; turning it on or wider needs confirm equal to \"grant official add-ons what they declare\" or \"grant any library add-on what it declares\"; turning it off keeps the grants it made unless revokeOnOff is true. A write takes effect for the next host call with no restart. A stale revision is 409 revision_conflict; repeating an operationId with the same request returns the same result and with another request is 409 operation_conflict. A deployment can lock the store (403 locked_by_deployment) or fix the blanket mode. Install from a file (administrators only, never tools; no MCP tool maps to any of it): POST /api/addons/files uploads an add-on zip made by make addons-zip as a multipart part named file (an administrator session or API key; staging runs nothing). The owner verifies the zip against the digest manifest it carries, refuses unsafe paths, links, wrong executable bits, too many or too large files and a wrong platform with a typed error (bad_zip, unsafe_path, unsupported_entry, too_large, too_many_files, compression_ratio, bad_manifest, digest_mismatch, wrong_platform, bad_mode), keeps the file for one hour for the uploading user and answers with fileId, sha256, addonId, version, platform, the host operations the manifest asks for, relation (new, upgrade, same or downgrade) and the origin local file, unsigned: nothing signs a local file. GET and DELETE /api/addons/files/{fileId} read and remove it. The install is POST /api/addons/host-grants/preview and /install with sourceId local-file and version equal to the fileId (action upgrade when the add-on is installed; downgrade true confirms an older version; the same version is refused); it needs the administrators own browser session like every host access write."},
	{Name: "plugins", Description: "Plugins compatible with the Claude Code plugin format: marketplaces, browse, review, install, update and the per-user switch", Tags: []string{"Plugins"}, Intro: "A marketplace lists plugins and where to get them; GET /api/plugins/marketplaces lists them and administrators add (POST {source: owner/repo, an https git URL or an https marketplace.json URL}), change, remove and refresh them. GET /api/plugins/catalog browses the active marketplaces (q, marketplace, category, runs_code, offset, limit) and fetches nothing. An install is two steps: POST /api/plugins/inspect {plugin: name@marketplace} fetches the plugin at a full commit SHA, checks its files, computes the content digest and returns what it contributes, whether it runs code, and a preview token (one use, 15 minutes, the caller only); GET /api/plugins/inspect/{token}/files/{path} shows a file for review; POST /api/plugins/installs {token, scope} answers 202 with a jobID whose progress is in GET /api/operations (isPlugin). scope user installs a plugin that runs no code for the caller (plugins_user_installs); scope instance installs for everyone and is for administrators. A plugin that runs code (command hooks, stdio MCP servers, bin/, LSP, monitors or shell injections) is installed for everyone only, from the administrator's own browser session with the header X-LocalAI-Confirm set to the plugin ID; an API key or an MCP call gets 403 not_human_surface. A user install of a plugin installed for everyone answers 409 instance_installed. Updates are reviewed the same way (POST /api/plugins/installs/{id}/update/preview, then /update with the token and, when needsCodeReview, approved_files and X-LocalAI-Confirm set to the install ID); /rollback sets the previous version. PUT /api/plugins/installs/{id}/me {enabled, reenable, config, secrets, addresses, dryRun} keeps the settings of a plugin (userConfig; secrets are sealed and never returned, a person types them in the web UI) and turns an install on or off for the caller: an install for everyone starts off, and one that gained code answers 409 needs_reenable until reenable is true. PUT /api/chats/{id}/plugins {off: [install IDs]} switches plugins off in one chat. The routes need the plugins feature (on by default) and answer 503 plugins_unavailable when the server has no data path or no chat files."},
	{Name: "library-sources", Description: "Library sources of add-ons, backends and models", Tags: []string{"library"}, Intro: "Administrators only. GET /api/library/sources lists every source of the add-on, backend and model kinds, shipped defaults and removed defaults (tombstones) included, with kind, id, name, url, mirrors, enabled, default, removed, suspended, a conflict message and the last fetch state. POST /api/library/sources adds a source of your own ({kind: addon|backend|model, url, id, name, format: library|gallery, issuer, identity, identity_regex, source_repository}); issuer and identity go together and pin the signer of an oci:// add-on library, whose artifact must then be signed by that issuer and exact identity (400 when only one is set, or when the source is not an oci:// add-on library); identity_regex, an anchored pattern, takes the place of identity only together with source_repository, the https URL of the repository the signature must be made for (400 for a pattern alone); the same kind and URL twice is a 409. POST /api/library/sources/{id}/enable and /disable turn one on or off (enabling a removed default brings it back). PUT /api/library/sources/{id} changes the url and the mirrors of a source ({url, mirrors}; a field left out stays, and one must be set): a new url is checked as POST checks it (400), is a 409 when another source of the kind has it, and the source is read again from it; the url of a fixed source (approved by a signed package) cannot be changed (409). Mirrors replace those of a model or backend source; POST also takes mirrors. Each mirror is an http(s), github:, oci:// or file:// address, at most 8. DELETE /api/library/sources/{id} removes a source; a shipped default stays as a tombstone so it does not return at the next start. The routes work on the store that `local-ai library` edits. On a frontend (--addons-role=frontend) the routes forward to the add-on owner, which is the only writer; they answer 503 when the owner is not reachable or runs on another platform. `GET /backends/library/updates` and `POST /backends/library/install` forward the same way. The runtime setting official_libraries (default on) turns every shipped default off at once: they stay listed with suspended true. No MCP tool maps to these routes."},
	{Name: "sharing", Description: "Sharing of the resource kinds that are not add-ons, by grant or with everyone", Tags: []string{"Sharing"}, Intro: "A service registers its resource kind with the host (for example example:note) and its resources are shared here. GET /api/shares/{kind} lists what the caller owns and what was shared with the caller, with the caller's role and the owner's display name. The owner reads the grants with GET /api/shares/{kind}/{resourceId}/grants, sets one with PUT .../grants/{principal} {role} and removes one with DELETE .../grants/{principal}; GET .../users?q= is the user picker. The roles are the ones the kind grants (use and manage, for example) and each kind says what each role may do; the owner is implicit and cannot be granted. The principal @everyone, on a kind that allows it, is every active named account, accounts created later included; it and a user's own grant add up and are revoked apart. Lowering or revoking stops the admitted work the grant allowed before it answers. Everything but the listing accepts only the owner's own browser session (same-origin fetch, X-LocalAI-Confirm equal to the resource ID, no API key, no tool, agent or MCP marker). Local-owner mode answers 409 sharing_disabled. An unknown kind or resource and a resource of someone else get the same 403. Needs a named account, not the addons feature; a kind may name a feature of its own, checked on every call. The user picker searches every active named account and keeps those the kind accepts. Add-on resources are shared through /api/addons/resources/{resourceId}/grants instead. The host shares three kinds of its own: connection, a connector binding (role use only, never @everyone, needs the connectors feature; the grantee's chats and agents run the binding's add-on tools with its credential and never read its token or settings), whose ID comes from POST /api/chats/connectors/{id}/share; collection (roles viewer and editor, @everyone allowed, needs the collections feature), whose ID comes from POST /api/collections/{name}/share; and agent, a saved agent (roles use and viewer, @everyone allowed, needs the agents feature; use chats with it as yourself, viewer also reads the definition; only the owner edits, exports or shares it), whose ID comes from POST /api/chats/agents/{id}/share. For an agent, the owner reads GET /api/chats/agents/{id}/references: what it uses, each collection, connection or add-on resource with share {kind, resource_id, options, roles}, where options are the choices its kind can grant and roles the role of each choice; a person who may use it reads GET /api/chats/agents/{id}/needs: each thing it uses, its network preset and its opt-in tool groups, with the state ok, missing, unavailable or ask. Sharing the agent shares nothing it uses. Sharing is never a tool."},
	{Name: "addon-navigation", Description: "The built-in tiles, the per-user pins and the pins for everyone of the Add-ons drawer", Tags: []string{"AddonNavigation"}, Intro: "GET /api/addons/builtin lists the page add-ons the caller may open. GET and PUT /api/addons/pins read and replace the caller's ordered pins. GET /api/addons/pins/global lists the pins for everyone and PUT replaces them (administrators, at most 8). GET and PUT /api/addons/pins/dismissed read and replace the pins for everyone that the caller removed. All of them need an authenticated caller; none needs the addons feature or the administrator role. GET, PUT and DELETE /api/addons/{id}/delegation read and set what the caller delegates to one add-on: a connection, a model and saved agents with their tools (for connector.notify, connector.actions, model.chat, agent.run, tool.call and conversation.post); they need the addons feature, and a change needs the caller's own browser session. With several connections each carries the purposes the add-on declares, and each delegated agent may have roles the add-on declares. GET and POST /api/addons/{id}/agent-setup read what the add-on suggests for the caller's saved agents (the add-on, its skills, instructions and act grants) with where each agent stands, and apply the changes the caller ticks to one agent, all or none, with an undo; they also need the agents feature, and a change needs the caller's own browser session. For an add-on whose events name people to remind (reminders in the apps list), GET and PUT /api/addons/{id}/reminders/{resource} read and save the caller's own reminders for a resource they can see ({atTime, leadMinutes, summary, summaryAt, zone, language}, or {dismissed: true}), and POST .../test sends a test message where they allowed it, at most 5 an hour; the inbox and the connections are chosen with the delegation routes. They need the addons feature, and a change or a test needs the caller's own browser session. For an add-on that asks for connector.notify, GET /api/addons/{id}/places lists where it can reach the caller and what they granted, PUT grants a place, DELETE /api/addons/{id}/places/{destination} removes it and POST /api/addons/{id}/places/test sends one fixed test line; choosing a place is the permission to send there, so a change or a test needs the caller's own browser session and no model tool does it."},
	{Name: "storage", Description: "Storage reclaim: what models, outputs and staged files use, and the plan or run that deletes the least recently used ones", Tags: []string{"storage"}, Intro: "Administrators only. GET /api/storage returns, for each category (models, outputs, staging), available, enabled, used_bytes, item_count, protected_count, limits (max_size_bytes, min_free_bytes, min_free_percent, ttl_seconds), disk_free_bytes and disk_total_bytes, and recent_events: the last deletions {time, category, id, size_bytes, last_used, reason}. POST /api/storage/reclaim {category, dry_run} returns the plan: evict (the items in deletion order, with size_bytes, last_used and reason ttl, size_cap or free_space; at most 200 are listed and evict_total is the count), protected (items in use, never deleted; protected_total), skipped (items that came into use before the delete), deleted (deleted_total), bytes_freed, sufficient and shortfall_bytes. dry_run is true when left out; send false to delete. A dry run also takes incoming_bytes, to plan for a download that has not happened (when the plan is not sufficient it names limit_kind and limit_bytes), and for models include_items, which adds items: every model with size_bytes, last_used, protected, position (place in the order of deletion, 0 when never deleted) and due_reason (set when the next check deletes it). A model install that cannot meet the limit fails in its job: the job status carries storage_limit {category, needed, limit, limit_kind, shortfall_bytes}. A real run deletes only when the category is enabled (409 storage_reclaim_disabled otherwise) and the whole plan meets the limits; if protected items make that impossible nothing is deleted and the answer is 507 {error: {type storage_limit, category, needed, limit, limit_kind max_size, min_free or disk_total, shortfall_bytes}}. An item id is a model name, or the path of a file below the directory of its category. The limits are runtime settings (reclaim_<category>_enabled, _max_size, _min_free, _ttl); reclaim is off until a category is enabled (staged models on a distributed worker are the exception, on by default). In distributed mode the models category is not available. Distributed mode, per worker: GET /api/nodes/{id}/reclaim (settings in force with source default, flag or override, availability and unavailable_reason, disk usage, staged models, recent_events), PUT /api/nodes/{id}/reclaim/settings {models:{enabled,max_size,min_free,ttl},staging:{...}} and DELETE (?category=) set and clear the override without a restart, POST /api/nodes/{id}/reclaim/run {category: models or staging, dry_run default true}; each protected item of its plan carries protected_reason (in_use, pinned, replica, recent, transferring, unknown or blocked; absent from an older worker), and a refused real run answers 409 storage_reclaim_blocked with the reason code in error.reason. An older or unreachable worker answers 200 with supported or reachable false. Staged models are reclaimed by default on workers."},
	{Name: "fine-tuning-quantization", Description: "Export status of the fine-tuning and quantization add-ons", Tags: []string{"fine-tuning", "quantization"}, Intro: "GET /api/fine-tuning/status and GET /api/quantization/status return {\"model_exports\": bool}. It is false only when this instance does not see the models path of the add-on owner, so exporting or importing a model here would write where the owner cannot read; it is the same value as the model_exports key of GET /api/features. The routes need an authenticated caller with the fine-tuning or quantization permission and answer 503 when add-ons are off. No MCP tool maps to them: the value is a read-only switch for the add-on UIs."},
	{
		Name:        "chat-inference",
		Description: "OpenAI-compatible chat completions, text completions, and embeddings",
		Tags:        []string{"inference", "embeddings"},
		Intro:       "Set \"stream\": true for SSE streaming. Supports tool/function calling when the model config has function templates configured.",
	},
	{
		Name:        "moderation",
		Description: "OpenAI-compatible text moderation using a local completion model",
		Tags:        []string{"moderation"},
		Intro:       "POST /v1/moderations accepts a text string or array plus a LocalAI completion model. LocalAI constrains the model to the OpenAI moderation category schema and returns one result per input. Multimodal moderation inputs are not yet supported.",
	},
	{
		Name:        "audio",
		Description: "Text-to-speech, voice activity detection, transcription, speaker diarization, sound classification, and sound generation",
		Tags:        []string{"audio"},
		Intro:       "GET /v1/audio/voices lists named voices for installed TTS models and accepts an optional model filter. Voice activity detection (/v1/vad and /vad) accepts a JSON array of 16 kHz mono float samples, or a multipart file plus model; the file is removed after the response and the body limit is the server upload limit. Diarization (/v1/audio/diarization) returns speaker-labelled time segments. Backends with native ASR-diarization (vibevoice-cpp) can also emit per-segment text via include_text=true; backends with a dedicated pipeline (sherpa-onnx + pyannote) emit segmentation only. include_sounds=true adds timed sound events (start, end, label, confidence) when the model has a sound companion, otherwise 501 include_sounds_unsupported. Response formats: json (default), verbose_json (adds speakers summary + text), rttm (NIST format). Sound classification (/v1/audio/classification) returns scored AudioSet sound-event tags (audio tagging via the ced backend); top_k and threshold control the returned set.",
	},
	{
		Name:        "voice-library",
		Description: "Create, preview, list, and delete reusable voice-cloning reference profiles",
		Tags:        []string{"voice-profiles"},
		Intro:       "Profiles persist below the LocalAI data directory as private PCM-WAV references plus exact transcripts. Every route needs the audio_speech feature. A user creates and deletes their own profiles (at most 20 each); an administrator's profiles, and those stored before ownership existed, are instance-wide: every user can use them and only an administrator can delete them. A user lists, previews and speaks with their own and the instance-wide profiles; another user's profile answers 404. An administrator manages all. Pass the returned `voice` URI to /v1/audio/speech or /tts. LocalAI resolves the URI at request time and never exposes a filesystem path.",
	},
	{
		Name:        "images",
		Description: "Image generation and inpainting",
		Tags:        []string{"images"},
	},
	{
		Name:        "model-management",
		Intro:       "GET /api/models/{id}/load-status reports job_id and the lease of a distributed load. Admin POST /api/models/{id}/load-cancel needs that job_id: 200 means stopped or gone, 202 means the cancel is recorded and the stop is pending (retry_after says when the model is released regardless), 409 means a different attempt is current. Never cancel a replacement attempt. GET /api/previous-versions lists the one version kept from before the last update of each backend and model; POST /api/previous-versions/{kind}/{name}/rollback goes back to it when available is true.",
		Description: "Browse the gallery, install, delete, upgrade, and manage models and backends",
		Tags:        []string{"models", "backends", "updates"},
	},
	{
		Name:        "config-management",
		Description: "Discover, read, and modify model configuration fields with VRAM estimation",
		Tags:        []string{"config"},
		Intro:       "Fields with static options include an \"options\" array in metadata. Fields with dynamic values have an \"autocomplete_provider\" for runtime lookup. GET /api/engines lists the engines whose runtime settings LocalAI maps (add ?backend=NAME to find the engine of a model backend); GET /api/engines/{engine}/settings-schema returns the settings and the capabilities of one. With the command-line capability, POST /api/engines/{engine}/parse-command turns a pasted command into model config keys (the text is never run) and POST /api/engines/{engine}/command-preview writes the command of a config. With the tensor-placement capability, POST /api/engines/{engine}/placement builds or recognises an expert placement entry. Placement is opt-in.",
	},
	{
		Name:        "monitoring",
		Description: "System metrics, backend status, API and backend traces, backend process logs, and system information",
		Tags:        []string{"monitoring"},
		Intro:       "Includes real-time backend log streaming via WebSocket at /ws/backend-logs/:modelId. GET /api/load-outcomes says how the last load of each model ended, with the error of a failed one. GET /api/backend-runs lists the backend processes, here and on the workers, and how each one ended (stopped by LocalAI and why, or crashed with its exit code or signal); GET /api/backend-logs/{modelId}?run=ID returns the last stored lines of one of them.",
	},
	{
		Name:        "mcp",
		Description: "Model Context Protocol — tool-augmented chat with MCP servers",
		Tags:        []string{"mcp"},
		Intro:       "The model's config must define MCP servers. The endpoint handles tool execution automatically.",
	},
	{
		Name:        "video",
		Description: "Video generation from text prompts with optional image or audio conditioning",
		Tags:        []string{"video"},
		Intro:       "POST /video accepts start_image, end_image, and audio as public URL, base64, or data URI. Backend-specific tuning is passed as string values in params.",
	},
	{
		Name:        "3d",
		Description: "3D mesh generation, remeshing, and animation (binary glTF / GLB)",
		Tags:        []string{"3d"},
		Intro:       "POST /3d/generations accepts a conditioning image as public URL, base64, or data URI (no text prompt) and returns one .glb asset as a URL under /generated-3d or as b64_json. quality selects the mesh pipeline (auto|coarse|512|1024); background controls solid-background removal (auto|keep|black|white); step, texture_steps, and cfg_scale tune the flow sampling. POST /3d/remesh accepts multipart model, mesh (GLB), and a single detail percentage to return a watertight print-ready GLB; the enclosing offset is derived automatically. POST /3d/animate accepts named inputs with type and data, plus string-valued params. Consult the selected model's three_d_operations from /v1/models/capabilities for its required inputs, parameters, and output type. Kimodo produces text-conditioned animated skeletons without a mesh or skin; animation inputs are not universally text-only.",
	},
	{
		Name:        "forecast",
		Description: "Time-series forecasting: quantile trajectories for numeric series, with optional covariates",
		Tags:        []string{"forecast"},
		Intro:       "POST /v1/forecast accepts { model, prediction_length, series: [{ id, target, past_covariates, known_covariates, past_categorical, known_categorical }], quantiles, max_context }. target is [variates][steps], or a flat array for one variate; null marks a missing value. known_* rows hold steps + prediction_length values. Series of different shapes may share one request: the response keeps the request order. quantiles defaults to 0.1, 0.5 and 0.9 and must be levels the model was trained on. Forecast models serve this route only; they do not appear as chat models. CPU only.",
	},
	{
		Name:        "face-recognition",
		Description: "Face verification (1:1), identification (1:N), embedding, and demographic analysis",
		Tags:        []string{"face-recognition"},
		Intro:       "The /v1/face/register, /identify, and /forget endpoints build on a vector store — registrations are in-memory by default and lost on restart. Use /v1/face/embed for a raw embedding; /v1/embeddings is OpenAI-compatible and text-only.",
	},
	{
		Name:        "voice-recognition",
		Description: "Speaker verification (1:1), embedding, and demographic analysis from voice",
		Tags:        []string{"voice-recognition"},
		Intro:       "Voice (speaker) recognition — the audio analog to /v1/face/*. Use /v1/voice/verify for 1:1 speaker comparison, /v1/voice/identify for 1:N match against the registered store, /v1/voice/{register,forget} to manage that store, /v1/voice/embed for a raw speaker-encoder vector, and /v1/voice/analyze for age / gender / emotion inferred from speech. Registrations are in-memory by default and lost on restart. Audio inputs accept URL, base64, or data-URI; /v1/embeddings remains text-only.",
	},
	{
		Name:        "decisions",
		Description: "Typed local decisions through OpenAI-compatible /v1/decisions and SystemOne APIs",
		Tags:        []string{"systemone"},
		Intro:       "POST /v1/decisions accepts { model, input, questions: [{ type: predicate|choice|score, name, instructions, choices, levels }] } and returns ordered answers with typed string/boolean choices. It shares SystemOne execution and backend limits. POST /v1/systemone accepts { model, state, questions: { <id>: { type: choice|noul|score, instructions, criteria } } }. Both answer all questions in one pass. /v1/systemone/permute re-runs one choice question under n_perm option orders; /v1/systemone/separate answers each question in its own pass. Decision models declare known_usecases: [decisions]; /permute and /separate return 400 for these models. Zero-shot NER models declare token_classify and serve all four routes through the NER path. A vllm-cpp config with no declared usecases is treated as a decision model. Confidence comes from the local pipeline, without an OpenAI calibration guarantee. Usage reflects backend counts; unavailable detail breakdowns are empty objects. /v1/decisions accepts user messages with input_text and inline PNG/JPEG input_image parts; only default auto detail is supported. Text and images are flattened into SystemOne state and an image list. External URLs are never fetched. safety_identifier is compatibility metadata, not a safety service or authentication identity. Text-only bodies are limited to 64 KiB, image-bearing bodies to 16 MiB, and requests to 64 questions. Shared image limits and backend capability checks apply; see the Decisions API docs.",
	},
	{
		Name:        "branding",
		Description: "Whitelabel the instance: configure name, tagline, logo, and favicon",
		Tags:        []string{"branding"},
		Intro:       "GET /api/branding is public so the login screen can render the configured logo before authentication. Text fields are saved through POST /api/settings; binary assets (logo, horizontal logo, favicon) use multipart upload at /api/branding/asset/{kind} and are served back from /branding/asset/{kind}. An add-on with the branding.set grant can put a layer under these values; GET /api/branding then also returns accent_light and accent_dark, and a value of the administrator always wins.",
	},
	{
		Name:        "prompt-cache",
		Description: "The disk prompt cache of llama.cpp: usage, clear for administrators, clear my cached prompts for a user",
		Tags:        []string{"prompt-cache"},
		Intro:       "GET /api/prompt-cache (admin) reports each node: cache size, free disk, effective cap and state (on, paused_low_disk, disabled_disk_full) and the size of each model. POST /api/prompt-cache/clear (admin) {model} clears one model, or every model with no body. DELETE /api/prompt-cache/mine clears the cached prompts of the caller and of its client keys; entries of the shared namespace stay. The settings are prompt_cache_disk* in /api/settings. In distributed mode the report lists every worker (with an error for one that did not answer) and a total, and a clear reaches every worker; a worker that is offline applies it when it is back.",
	},
	{
		Name:        "usage-and-billing",
		Description: "Per-user token usage and request counts, with optional cost tracking",
		Tags:        []string{"usage"},
		Intro:       "GET /api/usage returns the current user's token usage in time-bucketed form (day/week/month/all). In single-user no-auth mode the records are attributed to a synthetic local user with stable UUID, so this endpoint and the dashboard work without --auth. /api/usage/all is the cluster-wide view and requires admin (the local user is admin in single-user mode). UsageRecord fields include RequestedModel/ServedModel and PreFilter/PostFilterPromptTokens for routing- and PII-aware accounting.",
	},
	{
		Name:        "pii-filtering",
		Description: "Inspect the NER-based PII filter applied to chat requests",
		Tags:        []string{"pii"},
		Intro:       "PII redaction is NER-based and request-side. A consuming model opts in with `pii: { enabled: true, detectors: [<model>] }` where each detector is a token-classification (token_classify) model. The detection policy lives on the detector model itself in a `pii_detection:` block: `{ min_score, default_action (mask|block|allow), entity_actions: { GROUP: action } }`. Multiple detectors union their hits; overlapping spans resolve to the strongest action (block > mask > allow). PII defaults OFF for non-proxy backends and ON for proxy-* (cloud passthroughs). Besides the inline path, two synchronous service endpoints expose the same engine without an inference request: POST /api/pii/analyze returns the detected entity spans (entity_type, source ner|pattern, start/end, score, action) without mutating the text, and POST /api/pii/redact applies the policy — returning redacted_text, or 400 (type pii_blocked) with the offending entities when a block action fires. Both take `{ text, detectors:[<model>...] }` (or `model` to inherit a consuming model's detectors), require the pii_filter feature (any authenticated user), and record audit events with an `origin` of pii_analyze / pii_redact. GET /api/pii/events returns recent redaction events filtered by correlation_id / user_id / pattern_id / origin (middleware|proxy|pii_analyze|pii_redact); events carry `<source>:<GROUP>` ids — e.g. `ner:EMAIL` for the neural detector, `pattern:ANTHROPIC_KEY` for the regex pattern tier — and an 8-char hash prefix, never the matched value (admin or local-user only). The legacy regex pattern tier and its endpoints (/api/pii/patterns, /test, /decide) were removed.",
	},
	{
		Name:        "middleware-admin",
		Description: "Inspect and configure the routing-module middleware (PII filter and routing)",
		Tags:        []string{"middleware", "pii", "router"},
		Intro:       "GET /api/middleware/status is the single round-trip the /app/middleware admin page reads to render the current state: every model's resolved PII enabled state and the NER detector models it references, recent event count, and the active routing models with their classifier configurations. Admin-only (the synthetic local user is admin in no-auth mode). PII detection policy is edited on each detector model's `pii_detection:` block via the model-config tools/UI — there is no global pattern set to mutate. GET /api/router/decisions returns the routing decision log filtered by correlation_id / user_id / router_model. The same surface is exposed as MCP tools (`get_middleware_status`, `get_pii_events`, `get_router_decisions`) for agent-driven inspection.",
	},
	{
		Name:        "failover",
		Description: "Model failover chains: target health, pinning and switch events",
		Tags:        []string{"failover"},
		Intro:       "A failover chain is a model config with a failover block. Requests for the chain name are served by its highest-priority healthy target; the X-LocalAI-Served-Model response header names it. Subscribe to GET /api/failover/events (SSE) to follow switches.",
	},
	{
		Name:        "remotes",
		Description: "Remotes: use the models of another LocalAI or of an OpenAI-compatible or Anthropic endpoint",
		Tags:        []string{"remotes"},
		Intro:       "A remote saves the address and key of another server (kind localai, openai or anthropic). POST /api/remotes/test lists the models of a remote without saving anything; a failed test is a 200 answer with ok=false and the failed step. POST /api/remotes saves it and turns each chosen model into a model config (an entry) that carries only the remote id. The API key is write-only: it is stored sealed and no route returns it, only key_set. POST /api/remotes/{id}/refresh records the models the remote lists now (new) and the adopted ones it dropped (unavailable); POST /api/remotes/{id}/adopt adds entries for chosen models. PATCH changes the name, url or key (an empty api_key removes the key). DELETE takes entries=keep (default, the entries stay as plain models) or entries=remove. To add another LocalAI over P2P, send POST /api/remotes with invite (an invite link of kind remote) instead of url and api_key: P2P must be on (p2p_mode connect or share), the answer carries the confirmation phrase, the remote has transport p2p, url p2p://<peer ID> and a p2p object with the local port and the tunnel state, and the address cannot change later. Federation serves one model name from several LocalAI instances: GET /api/federation lists the instances (this server, id local, and every remote of kind localai with its models and P2P path) and the groups; POST /api/federation/groups takes name, members (at least two model names: models of this server or entries of remotes) and policy least_busy (default) or round_robin; PATCH /api/federation/groups/{name} changes policy or members; POST /api/federation/groups/{name}/drain with {model, drain} stops or restarts new requests to one member; DELETE removes the group and keeps the members. A member that fails is marked down and the request moves to the next one. All routes are admin only.",
	},
	{
		Name:        "p2p",
		Description: "P2P: pair devices and other servers by invite link, list and revoke them, and manage the relays",
		Tags:        []string{"p2p"},
		Intro:       "The P2P layer has three modes, set with the runtime setting p2p_mode (or --p2p-mode): off, connect (this server dials out to remotes over P2P and accepts nobody) and share (it also accepts paired devices; needs authentication). GET /api/p2p/status works in every mode. In share mode with mDNS, GET /api/p2p/lan and POST /api/p2p/lan/decision are for administrators comparing four words on two screens. Never automate this comparison or approve a peer on someone's behalf. Both approvals create a device on each instance (lan_paired true) without sign-in or a model key. The invite, device and relay routes need mode share and answer 409 naming the mode otherwise. POST /api/p2p/invites returns a one-time link (localai://pair?...) that is shown once; kind device gives P2P admission only, kind remote also issues an API key for models only: limited to models when the request lists them, else every model a client key may use (also models added later); all_models true asks for every model explicitly and gets 400 together with a non-empty models. GET /api/p2p/invites and /api/p2p/devices show the grant of a remote as all_models or models. A remote invite needs a user account: made with the API key of LOCALAI_API_KEY it gets 409 with error type needs_account. A device redeems the link over P2P with POST /api/p2p/redeem, a route the normal HTTP listener does not serve (404): a wrong, used, canceled or expired code all get 410, and 5 wrong codes per peer per hour give 429. A paired device reads the current routes to this server over P2P with GET /api/p2p/routes (server, addrs, relays, hints; the lists of a link without code or pass); it is also served over P2P only, and a peer that is not paired gets 403. DELETE /api/p2p/devices/{id} revokes a device: its connections close at once and every relay drops it. POST /api/p2p/identity/regenerate with {\"confirm\": true} makes a new peer ID and unpairs everything. A model-split worker (llama.cpp RPC or MLX) pairs with an invite of kind split whose labels.engine is llama (default) or mlx; GET /api/p2p/split-workers lists the workers with their state (online, offline, slow, limited, refused), and PATCH /api/p2p/split-workers/{id} with {\"allow_slow_path\": true} uses one that only a relay without a data limit reaches. A user with the feature p2p_pair pairs their own phone with the /api/p2p/me routes: POST /api/p2p/me/invites takes only label and ttl_seconds and mints a device invite with sign-in (relays, open relays and LAN addresses come from the admin setting p2p_user_pairing, GET and PUT /api/p2p/user-pairing); limits per user (max_devices, max_pending, max_ttl_seconds, 10 mints an hour) and 20 pending sign-in invites per server give 429 limit_reached; an invite or device of another user gives 404; a client key is refused. The redeem of a sign-in invite returns device_credential once; the device posts it over P2P to POST /api/p2p/device/session (served over P2P only, to paired peers) and gets a session cookie of its owner; every refusal gets the same 403. GET /api/p2p/devices shows owner_id, owner_name and sign_in and takes ?owner=. Sharing groups are named sets of paired peers and local accounts to which remotes and federation groups are shared (a sharing group is not a federation group, which routes one model name): GET and POST /api/p2p/groups, GET, PATCH and DELETE /api/p2p/groups/{id}, PUT, POST and DELETE /api/p2p/groups/{id}/shares (DELETE takes ?kind= and ?rid=) and GET /api/p2p/groups/matrix, all admin only; a paired device reads what its groups share with it over P2P with GET /api/p2p/groups/shares (served over P2P only). All other routes are admin only.",
	},
	{
		Name:        "intelligent-routing",
		Description: "Per-model `router:` configuration that classifies requests and rewrites the served model",
		Tags:        []string{"router"},
		Intro:       "Add a `router:` block to a ModelConfig to turn it into a routing model. The block declares a classifier (`score` — a small model ranks each policy label, Arch-Router-style; `colbert` — a reranker scores policy descriptions against the prompt; `knn` — similarity-weighted vote over a curated corpus of labelled example prompts), `policies` (the label vocabulary), `candidates` (downstream model + labels it serves; first candidate whose labels cover the active set wins, so order small → large), and a `fallback`. The knn classifier needs a `knn: { embedding_model }` block instead of a classifier_model, and reads a persisted corpus seeded via POST /api/router/{name}/corpus with `{entries: [{text, labels}]}` (admin-only; texts are embedded server-side, persisted under the state dir, and NEVER returned by any endpoint — GET /api/router/{name}/corpus/stats reports label counts only, DELETE /api/router/{name}/corpus wipes it). knn routes to the fallback whenever the prompt is less similar than knn.similarity_threshold to every corpus entry — out-of-corpus prompts are treated as undecidable rather than guessed. When a client addresses the routing model, the RouteModel middleware invokes the classifier, picks a candidate, and rewrites input.Model — the standard model-resolution path then runs ACL, disabled-state, and per-model PII against the chosen target. Depth-1 invariant: candidates must NOT themselves carry a `router:` block; runtime check returns 500 on violation. Decisions are logged to GET /api/router/decisions and surfaced in the /app/middleware Routing tab. POST /api/router/decide is the programmatic decision-oracle: external routers (e.g. an organisation-wide router service) send `{router, input}` and receive the classifier's label set + candidate model WITHOUT LocalAI rewriting, forwarding, or recording the call. Shares the classifier cache with the in-band path so warm-up costs are paid once.",
	},
}

// swaggerState holds parsed swagger spec data, initialised once.
type swaggerState struct {
	once  sync.Once
	spec  map[string]any // full parsed swagger JSON
	ready bool
}

var swState swaggerState

func (s *swaggerState) init() {
	s.once.Do(func() {
		var spec map[string]any
		if err := json.Unmarshal(swagger.SwaggerJSON, &spec); err != nil {
			xlog.Error("failed to parse embedded swagger spec", "err", err)
			return
		}
		s.spec = spec
		s.ready = true
	})
}

// filterSwaggerByTags returns a swagger fragment containing only paths whose
// operations carry at least one of the given tags, plus the definitions they
// reference.
func filterSwaggerByTags(spec map[string]any, tags []string) map[string]any {
	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[t] = true
	}

	paths, _ := spec["paths"].(map[string]any)
	allDefs, _ := spec["definitions"].(map[string]any)

	filteredPaths := make(map[string]any)
	for path, methods := range paths {
		methodMap, ok := methods.(map[string]any)
		if !ok {
			continue
		}
		filteredMethods := make(map[string]any)
		for method, opRaw := range methodMap {
			op, ok := opRaw.(map[string]any)
			if !ok {
				continue
			}
			opTags, _ := op["tags"].([]any)
			for _, t := range opTags {
				if ts, ok := t.(string); ok && tagSet[ts] {
					filteredMethods[method] = op
					break
				}
			}
		}
		if len(filteredMethods) > 0 {
			filteredPaths[path] = filteredMethods
		}
	}

	// Collect all $ref definitions used by the filtered paths.
	neededDefs := make(map[string]bool)
	collectRefs(filteredPaths, neededDefs)

	// Resolve nested refs from definitions themselves.
	changed := true
	for changed {
		changed = false
		for name := range neededDefs {
			if def, ok := allDefs[name]; ok {
				before := len(neededDefs)
				collectRefs(def, neededDefs)
				if len(neededDefs) > before {
					changed = true
				}
			}
		}
	}

	filteredDefs := make(map[string]any)
	for name := range neededDefs {
		if def, ok := allDefs[name]; ok {
			filteredDefs[name] = def
		}
	}

	result := map[string]any{
		"paths": filteredPaths,
	}
	if len(filteredDefs) > 0 {
		result["definitions"] = filteredDefs
	}
	return result
}

// collectRefs walks a JSON structure and collects all $ref definition names.
func collectRefs(v any, refs map[string]bool) {
	switch val := v.(type) {
	case map[string]any:
		if ref, ok := val["$ref"].(string); ok {
			if strings.HasPrefix(ref, swaggerDefsPrefix) {
				refs[ref[len(swaggerDefsPrefix):]] = true
			}
		}
		for _, child := range val {
			collectRefs(child, refs)
		}
	case []any:
		for _, child := range val {
			collectRefs(child, refs)
		}
	}
}

// swaggerToMarkdown renders a filtered swagger fragment into concise markdown.
func swaggerToMarkdown(skillName, intro string, fragment map[string]any) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(skillName)
	b.WriteString("\n")
	if intro != "" {
		b.WriteString("\n")
		b.WriteString(intro)
		b.WriteString("\n")
	}

	paths, _ := fragment["paths"].(map[string]any)
	defs, _ := fragment["definitions"].(map[string]any)

	// Sort paths for stable output.
	sortedPaths := make([]string, 0, len(paths))
	for p := range paths {
		sortedPaths = append(sortedPaths, p)
	}
	sort.Strings(sortedPaths)

	for _, path := range sortedPaths {
		methods, ok := paths[path].(map[string]any)
		if !ok {
			continue
		}
		sortedMethods := sortMethods(methods)
		for _, method := range sortedMethods {
			op, ok := methods[method].(map[string]any)
			if !ok {
				continue
			}
			summary, _ := op["summary"].(string)
			b.WriteString(fmt.Sprintf("\n## %s %s\n", strings.ToUpper(method), path))
			if summary != "" {
				b.WriteString(summary)
				b.WriteString("\n")
			}

			// Parameters
			params, _ := op["parameters"].([]any)
			bodyParams, nonBodyParams := splitParams(params)

			if len(nonBodyParams) > 0 {
				b.WriteString("\n**Parameters:**\n")
				b.WriteString("| Name | In | Type | Required | Description |\n")
				b.WriteString("|------|----|------|----------|-------------|\n")
				for _, p := range nonBodyParams {
					pm, ok := p.(map[string]any)
					if !ok {
						continue
					}
					name, _ := pm["name"].(string)
					in, _ := pm["in"].(string)
					typ, _ := pm["type"].(string)
					req, _ := pm["required"].(bool)
					desc, _ := pm["description"].(string)
					b.WriteString(fmt.Sprintf("| %s | %s | %s | %v | %s |\n", name, in, typ, req, desc))
				}
			}

			if len(bodyParams) > 0 {
				for _, p := range bodyParams {
					pm, ok := p.(map[string]any)
					if !ok {
						continue
					}
					schema, _ := pm["schema"].(map[string]any)
					refName := resolveRefName(schema)
					if refName != "" {
						b.WriteString(fmt.Sprintf("\n**Request body** (`%s`):\n", refName))
						renderSchemaFields(&b, refName, defs)
					}
				}
			}

			// Responses
			responses, _ := op["responses"].(map[string]any)
			if len(responses) > 0 {
				sortedCodes := make([]string, 0, len(responses))
				for code := range responses {
					sortedCodes = append(sortedCodes, code)
				}
				sort.Strings(sortedCodes)
				for _, code := range sortedCodes {
					resp, ok := responses[code].(map[string]any)
					if !ok {
						continue
					}
					desc, _ := resp["description"].(string)
					respSchema, _ := resp["schema"].(map[string]any)
					refName := resolveRefName(respSchema)
					if refName != "" {
						b.WriteString(fmt.Sprintf("\n**Response %s** (`%s`): %s\n", code, refName, desc))
						renderSchemaFields(&b, refName, defs)
					} else if desc != "" {
						b.WriteString(fmt.Sprintf("\n**Response %s**: %s\n", code, desc))
					}
				}
			}
		}
	}

	return b.String()
}

// sortMethods returns HTTP methods in a conventional order.
func sortMethods(methods map[string]any) []string {
	order := map[string]int{"get": 0, "post": 1, "put": 2, "patch": 3, "delete": 4}
	keys := make([]string, 0, len(methods))
	for k := range methods {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		oi, oki := order[keys[i]]
		oj, okj := order[keys[j]]
		if !oki {
			oi = 99
		}
		if !okj {
			oj = 99
		}
		return oi < oj
	})
	return keys
}

// splitParams separates body parameters from non-body parameters.
func splitParams(params []any) (body, nonBody []any) {
	for _, p := range params {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if in, _ := pm["in"].(string); in == "body" {
			body = append(body, p)
		} else {
			nonBody = append(nonBody, p)
		}
	}
	return
}

// resolveRefName extracts the definition name from a $ref or returns "".
func resolveRefName(schema map[string]any) string {
	if schema == nil {
		return ""
	}
	if ref, ok := schema["$ref"].(string); ok {
		if strings.HasPrefix(ref, swaggerDefsPrefix) {
			return ref[len(swaggerDefsPrefix):]
		}
	}
	return ""
}

// renderSchemaFields writes a markdown field table for a definition.
func renderSchemaFields(b *strings.Builder, defName string, defs map[string]any) {
	if defs == nil {
		return
	}
	def, ok := defs[defName].(map[string]any)
	if !ok {
		return
	}
	props, ok := def["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return
	}

	// Sort fields
	fields := make([]string, 0, len(props))
	for f := range props {
		fields = append(fields, f)
	}
	sort.Strings(fields)

	b.WriteString("| Field | Type | Description |\n")
	b.WriteString("|-------|------|-------------|\n")
	for _, field := range fields {
		prop, ok := props[field].(map[string]any)
		if !ok {
			continue
		}
		typ := schemaTypeString(prop)
		desc, _ := prop["description"].(string)
		b.WriteString(fmt.Sprintf("| %s | %s | %s |\n", field, typ, desc))
	}
}

// schemaTypeString returns a human-readable type string for a schema property.
func schemaTypeString(prop map[string]any) string {
	if ref := resolveRefName(prop); ref != "" {
		return ref
	}
	typ, _ := prop["type"].(string)
	if typ == "array" {
		items, _ := prop["items"].(map[string]any)
		if items != nil {
			if ref := resolveRefName(items); ref != "" {
				return "[]" + ref
			}
			it, _ := items["type"].(string)
			if it != "" {
				return "[]" + it
			}
		}
		return "[]any"
	}
	if typ != "" {
		return typ
	}
	return "object"
}

// APIInstructionResponse is the JSON response for a single instruction (?format=json).
type APIInstructionResponse struct {
	Name            string         `json:"name"`
	Description     string         `json:"description"`
	Tags            []string       `json:"tags"`
	SwaggerFragment map[string]any `json:"swagger_fragment,omitempty"`
}

// ListAPIInstructionsEndpoint returns all instructions (compact list without guides).
// @Summary List available API instruction areas
// @Description Returns a compact list of instruction areas with descriptions and URLs for detailed guides
// @Tags instructions
// @Produce json
// @Success 200 {object} map[string]any "instructions list with hint"
// @Router /api/instructions [get]
func ListAPIInstructionsEndpoint() echo.HandlerFunc {
	return func(c echo.Context) error {
		type compactInstruction struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Tags        []string `json:"tags"`
			URL         string   `json:"url"`
		}
		instructions := make([]compactInstruction, len(instructionDefs))
		for i, s := range instructionDefs {
			instructions[i] = compactInstruction{
				Name:        s.Name,
				Description: s.Description,
				Tags:        s.Tags,
				URL:         "/api/instructions/" + s.Name,
			}
		}
		return c.JSON(http.StatusOK, map[string]any{
			"instructions": instructions,
			"hint":         "Fetch GET {url} for a markdown API guide. Add ?format=json for a raw OpenAPI fragment.",
		})
	}
}

// GetAPIInstructionEndpoint returns a single instruction by name.
// @Summary Get an instruction's API guide or OpenAPI fragment
// @Description Returns a markdown guide (default) or filtered OpenAPI fragment (format=json) for a named instruction
// @Tags instructions
// @Produce json
// @Produce text/markdown
// @Param name path string true "Instruction name (e.g. chat-inference, config-management)"
// @Param format query string false "Response format: json for OpenAPI fragment, omit for markdown"
// @Success 200 {object} APIInstructionResponse "instruction documentation"
// @Failure 404 {object} map[string]string "instruction not found"
// @Router /api/instructions/{name} [get]
func GetAPIInstructionEndpoint() echo.HandlerFunc {
	byName := make(map[string]*instructionDef, len(instructionDefs))
	for i := range instructionDefs {
		byName[instructionDefs[i].Name] = &instructionDefs[i]
	}

	return func(c echo.Context) error {
		name := c.Param("name")
		inst, ok := byName[name]
		if !ok {
			return c.JSON(http.StatusNotFound, map[string]any{"error": "instruction not found: " + name})
		}

		swState.init()
		if !swState.ready {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": "swagger spec not available"})
		}

		fragment := filterSwaggerByTags(swState.spec, inst.Tags)

		format := c.QueryParam("format")
		if format == "json" {
			return c.JSON(http.StatusOK, APIInstructionResponse{
				Name:            inst.Name,
				Description:     inst.Description,
				Tags:            inst.Tags,
				SwaggerFragment: fragment,
			})
		}

		guide := swaggerToMarkdown(inst.Name, inst.Intro, fragment)
		return c.Blob(http.StatusOK, "text/markdown; charset=utf-8", []byte(guide))
	}
}
