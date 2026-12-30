// SPDX-License-Identifier: MIT
package hostops

// Risk words of a host operation, for the dialogs that ask an administrator to
// allow it.
const (
	RiskRead        = "read"
	RiskChangesData = "changes data"
	RiskNetwork     = "network"
	RiskRunsJobs    = "runs jobs"
)

type description struct{ title, text, risk string }

var descriptions = map[string]description{
	"pipeline.read":                {"Read asset pipelines", "Read saved pipeline configuration, execution history and outputs.", RiskRead},
	"pipeline.apply":               {"Run asset pipelines", "Save pipeline configuration and run or cancel asset generation stages.", RiskRunsJobs},
	"pipeline.upload":              {"Upload pipeline inputs", "Store uploaded images as inputs to asset pipelines.", RiskChangesData},
	"finetune.start":               {"Start fine-tuning", "Start fine-tuning jobs on this server's engines.", RiskRunsJobs},
	"finetune.stop":                {"Stop fine-tuning", "Stop fine-tuning jobs.", RiskRunsJobs},
	"finetune.get":                 {"Read a fine-tuning job", "Read the state of a fine-tuning job.", RiskRead},
	"finetune.list":                {"List fine-tuning jobs", "List fine-tuning jobs.", RiskRead},
	"finetune.checkpoints":         {"List checkpoints", "Read the checkpoints of fine-tuning jobs.", RiskRead},
	"finetune.progress":            {"Read job progress", "Read the progress of fine-tuning jobs.", RiskRead},
	"finetune.dataset":             {"Prepare datasets", "Prepare datasets for fine-tuning.", RiskChangesData},
	"finetune.export":              {"Export a trained model", "Export a trained model into the model store.", RiskChangesData},
	"quantize.start":               {"Start quantization", "Start quantization jobs.", RiskRunsJobs},
	"quantize.stop":                {"Stop quantization", "Stop quantization jobs.", RiskRunsJobs},
	"quantize.get":                 {"Read a quantization job", "Read the state of a quantization job.", RiskRead},
	"quantize.list":                {"List quantization jobs", "List quantization jobs.", RiskRead},
	"quantize.progress":            {"Read job progress", "Read the progress of quantization jobs.", RiskRead},
	"quantize.import":              {"Import a quantized model", "Import a quantized result into the model store.", RiskChangesData},
	"workspace.materialize":        {"Copy workspace files", "Copy files of a chat's workspace into the add-on's working area.", RiskChangesData},
	"workspace.commit":             {"Write results back", "Write results from the add-on's working area back to a chat's workspace.", RiskChangesData},
	"workspace.import":             {"Import workspace files", "Bring files into a chat's workspace.", RiskChangesData},
	"workspace.export":             {"Export workspace files", "Take files out of a chat's workspace.", RiskChangesData},
	"workspace.export.chat":        {"Export files of the calling chat", "Copy a file from the folder of the chat that called the add-on, and no other file.", RiskRead},
	"workspace.changes":            {"See workspace changes", "See which files of a chat's workspace changed.", RiskRead},
	"workspace.admin":              {"Check for an administrator", "Ask whether the current person is an administrator, for the add-on's settings.", RiskRead},
	"egress.check":                 {"Check network access", "Ask the host whether a network connection is allowed.", RiskNetwork},
	"egress.audit":                 {"Record network decisions", "Record the decision about a network connection in the audit log.", RiskNetwork},
	"connector.inbound":            {"Receive messages", "Let a connector hand incoming messages from outside to a chat.", RiskNetwork},
	"connector.file.put":           {"Receive files", "Move files from a connector into chats.", RiskChangesData},
	"connector.file.get":           {"Send files", "Move files from chats to a connector.", RiskChangesData},
	"client.jobs.start":            {"Start jobs for a client", "Start a saved task of the owner for a paired client.", RiskRunsJobs},
	"client.jobs.get":              {"Read a client's job", "Read the state and result of a job that a paired client started.", RiskRead},
	"client.jobs.cancel":           {"Cancel a client's job", "Cancel a job that a paired client started.", RiskRunsJobs},
	"client.workspace.list":        {"List a client's folders", "List the text files in the folders of your files that you gave to a paired client.", RiskRead},
	"client.workspace.read":        {"Read a client's folders", "Read text files from the folders of your files that you gave to a paired client.", RiskRead},
	"client.workspace.write":       {"Write to a client's folder", "Save text files in the one folder of your files that you gave to a paired client to write.", RiskChangesData},
	"credentials.set":              {"Set registry credentials", "Store a username and password for the registry hosts listed here, for downloads of this server.", RiskNetwork},
	"credentials.delete":           {"Remove registry credentials", "Remove the registry credentials the add-on set.", RiskChangesData},
	"credentials.status":           {"See registry credentials", "See which of its registry hosts have a credential, never the credential itself.", RiskRead},
	"system.info":                  {"Describe this machine", "See the LocalAI version, operating system, processor, memory and graphics devices.", RiskRead},
	"models.recommend":             {"Recommend models", "See which models of the galleries suit this machine.", RiskRead},
	"models.install":               {"Install models", "Download and install models from the galleries of this server.", RiskNetwork},
	"models.status":                {"Follow model installs", "Read the progress of the model installs the add-on started.", RiskRead},
	"backends.list":                {"List backends", "See the backends that are installed or available on this server.", RiskRead},
	"backends.install":             {"Install backends", "Download and install backends, which are programs that run on this server, from its galleries.", RiskNetwork},
	"backends.upgrade":             {"Upgrade backends", "Replace installed backends with the newer builds of the galleries.", RiskNetwork},
	"backends.status":              {"Follow backend installs", "Read the progress of the backend installs the add-on started.", RiskRead},
	"settings.updates.get":         {"See update settings", "See whether backends and add-ons upgrade on their own.", RiskRead},
	"settings.updates.set":         {"Change update settings", "Turn the automatic upgrades of backends and add-ons on or off.", RiskChangesData},
	"branding.set":                 {"Change how this server looks", "Set the name, tagline, logos and accent colours that everyone sees, also before signing in. Your own branding settings come first.", RiskChangesData},
	"branding.clear":               {"Restore the look of this server", "Remove the branding the add-on set.", RiskChangesData},
	"users.limit.set":              {"Limit the number of accounts", "Set the most accounts this server allows; new sign-ups are refused above it. Existing accounts are kept.", RiskChangesData},
	"users.limit.clear":            {"Remove the account limit", "Remove the limit on accounts that the add-on set.", RiskChangesData},
	"users.limit.status":           {"See the account limit", "See the limit on accounts that the add-on set, never the limit of another add-on.", RiskRead},
	"p2p.relays.set":               {"Set the P2P relays", "Replace the list of relays this server uses for P2P. The server restarts its P2P host once. A relay list set when the server started takes precedence.", RiskChangesData},
	"p2p.relays.credential.set":    {"Set a relay token", "Store the token this server presents to a relay on the hosts listed here. It is never shown again.", RiskNetwork},
	"p2p.relays.credential.delete": {"Remove a relay token", "Remove a relay token the add-on set.", RiskChangesData},
	"p2p.status":                   {"See the P2P status", "See the peer ID of this server and the state of each relay, and whether the add-on holds a token for it, never the token.", RiskRead},
	"setup.complete":               {"Finish the setup page", "Stop sending administrators from the home page to this add-on's setup page.", RiskChangesData},
	"setup.reopen":                 {"Ask for setup again", "Send administrators from the home page to this add-on's setup page until it is done.", RiskChangesData},
	"events.emit":                  {"Report changes", "Tell your watches when something in the add-on is added, changed or removed.", RiskRead},
	"events.subscribe":             {"React to events", "Receive the events of other add-ons that it subscribes to, with the data of each event.", RiskRead},
	"client.list":                  {"List paired clients", "List the names of the paired clients that may use this add-on.", RiskRead},
	"delegation.get":               {"See your choices", "See which connection, model and agents you chose for the add-on, and the names of the tools you ticked.", RiskRead},
	"connector.notify":             {"Message you", "Send you messages, with buttons, on the connection you choose for the add-on, also when you are not using it.", RiskNetwork},
	"connector.actions":            {"Read your answers", "Read which button of its messages you or an allowed sender tapped.", RiskRead},
	"model.chat":                   {"Use your model", "Run the model you choose for the add-on, also when you are not using it. It counts against your usage and quota.", RiskRunsJobs},
	"agent.run":                    {"Run your agent", "Run the saved agents you choose for the add-on, with only the tools you allow, also when you are not using it. It counts against your usage and quota.", RiskRunsJobs},
	"agent.result":                 {"Read your agent's runs", "Read the state and the reply of the agent runs that the add-on started.", RiskRead},
	"conversation.get":             {"Know where you use it", "When you use one of its tools in a conversation, get a reference that lets it post back there later. The reference says nothing about the conversation.", RiskRead},
	"conversation.post":            {"Post into your conversations", "Write messages into the conversations in which you used it, if you allow it, also on the connection they are on. It cannot read them.", RiskChangesData},
	"inbox.post":                   {"Notify you in LocalAI", "Add notifications to your LocalAI inbox, if you allow it, also when you are not using it. Browsers where you turned notifications on get them too.", RiskChangesData},
	"resources.register":           {"Register its resources", "Make the host know a resource that the add-on keeps itself, so you can give it to a saved agent. It acts only for you and only while you use it.", RiskChangesData},
	"resources.release":            {"Release its resources", "Remove a resource the add-on registered for you from the host's list. The add-on keeps its own data.", RiskChangesData},
	"tool.call":                    {"Read with your tools", "Run the reading tools you tick for your agents, without the model, and see what they return, also when you are not using it. It never runs a tool that writes, sends or spends.", RiskRead},
}

// DescribeOperation gives the short title, one plain sentence and the risk word of a
// host operation, for the install dialog and the host access page. ok is
// false for a name the host does not register. A test fails when a supported
// operation has no description.
func DescribeOperation(op string) (title, text, risk string, ok bool) {
	d, ok := descriptions[op]
	return d.title, d.text, d.risk, ok
}
