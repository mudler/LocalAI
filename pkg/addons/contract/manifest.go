// SPDX-License-Identifier: MIT
// Package contract defines version-one addon manifests and runtime wire DTOs.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const SchemaVersion = 1

// HostSDKVersion is the add-on UI SDK version this host provides. Version 2
// adds the shared UI primitives, the hooks, the viewer and sdk.core.fetch. An
// add-on declares the range it accepts in ui.sdk; a host outside that range
// refuses it at install.
const HostSDKVersion uint64 = 2

// SDKRefusal is the install-time refusal of an add-on whose ui.sdk range does
// not contain the host SDK version. Its text is meant for the administrator.
type SDKRefusal struct{ Min, Max, Host uint64 }

func (e *SDKRefusal) Error() string {
	return fmt.Sprintf("the add-on needs SDK %d to %d and this host provides SDK %d", e.Min, e.Max, e.Host)
}

// Bounds of the optional apps-surface fields. They are character counts, not
// bytes, so a title in any script has the same room.
const (
	MaxTitleChars       = 80
	MaxDescriptionChars = 280
	// MaxSetupChars bounds the setup text of an add-on or of a connector kind.
	MaxSetupChars = 120
	MaxLanguages  = 16
	// MaxIconBytes bounds a packaged icon. Package validation enforces it
	// against the real file.
	MaxIconBytes = 256 << 10
	maxAssetPath = 256
)

// LaunchModeAlways is the only launch mode of version one: the owner runs the
// addon for as long as it is enabled. An absent mode means the same.
const LaunchModeAlways = "always"

// ExecutionWSL2 is the value of osSettings.windows.execution for a package that
// is installed on a Windows host and whose executable, a linux/amd64 program,
// runs in a WSL 2 distribution (feature level 10). The owner starts it through
// wsl.exe and talks to it over its standard streams (see ChannelEnv).
const ExecutionWSL2 = "wsl2"

// OSSettings holds the runtime settings that apply on one OS only. Each
// key is an OS; the block of an OS other than the os of the manifest is
// refused, so a setting never applies by accident on another OS. A host that
// does not know the block refuses the manifest as it refuses any unknown field.
type OSSettings struct {
	Windows *WindowsSettings `json:"windows,omitempty"`
}

// WindowsSettings are the settings of a windows package.
type WindowsSettings struct {
	// Execution is the execution environment of the executable. The only
	// value is ExecutionWSL2, and only for a windows/amd64 package.
	Execution string `json:"execution"`
}

// validate refuses a block that sets nothing, the block of an OS other than
// goos, and any value but wsl2 on windows/amd64.
func (p *OSSettings) validate(goos, arch string) error {
	if p == nil {
		return nil
	}
	if p.Windows == nil {
		return fmt.Errorf("osSettings sets no OS block")
	}
	if goos != "windows" {
		return fmt.Errorf("osSettings.windows applies only to a windows package")
	}
	if p.Windows.Execution != ExecutionWSL2 || arch != "amd64" {
		return fmt.Errorf("unsupported osSettings.windows.execution %q: only %q on windows/amd64", p.Windows.Execution, ExecutionWSL2)
	}
	return nil
}

// IconTypes maps the extensions an icon may have to their media type.
var IconTypes = map[string]string{".png": "image/png", ".webp": "image/webp", ".jpg": "image/jpeg", ".jpeg": "image/jpeg"}

// GlyphTypes maps the extensions a glyph may have to their media type. The
// host uses the alpha of a glyph as a mask, so only types with alpha qualify.
var GlyphTypes = map[string]string{".png": "image/png", ".webp": "image/webp"}

type VersionRange struct {
	Min uint64 `json:"min"`
	Max uint64 `json:"max"`
}

func (r VersionRange) accepts(v uint64) bool {
	return r.Min > 0 && r.Max >= r.Min && v >= r.Min && v <= r.Max
}

// HostAPIVersion is the manifest API version of this host. It is the only
// one: a manifest declares the range {"min": 2, "max": 2}.
const HostAPIVersion uint64 = 2

// HostVersion, HostProtocolVersion and HostDataFormatVersion are the other
// version numbers a host reports in HostCompatibility. The host protocol
// is the process protocol of pkg/addons/sdk/protocol. The data format is the
// layout of the files an add-on keeps in its data directory.
const (
	HostVersion           uint64 = 1
	HostProtocolVersion   uint64 = 1
	HostDataFormatVersion uint64 = 1
)

// isHostAPI reports whether the range is exactly the manifest API of the host.
func (r VersionRange) isHostAPI() bool {
	return r.Min == HostAPIVersion && r.Max == HostAPIVersion
}

// HostFeatureLevel is the feature level of this host. The level counts the
// additive manifest features a host understands, apart from the integer
// versions above, so a new optional field does not make every published
// add-on incompatible. A manifest without a featureLevel needs level 1. A host
// older than the first level-2 field reads the field as unknown and refuses
// the manifest, as it refuses any unknown field.
//
// Level 2: capabilities.resources.agentScoped.
// Level 3: capabilities.ownerData.
// Level 4: the setup text (the top-level setup and connector kind setup).
// Level 5: capabilities.connector.kinds[].toolOnly.
// Level 6: capabilities.executionProvider.jobs.
// Level 7: capabilities.client (routes that a paired client may call).
// Level 8: a wildcard tail ({name...}) as the last segment of a client route.
// Level 9: capabilities.modelSearch (a source of the model-search slot).
// Level 10: osSettings (OS-specific runtime settings; osSettings.windows.execution
// "wsl2" runs a Linux executable in WSL 2 on Windows).
// Level 11: capabilities.toolDefinitions[].deferred (a chat offers the tool
// through the tool search).
// Level 12: capabilities.events (event types an add-on reports to watches) and
// capabilities.connector.kinds[].actions (buttons on a message).
// Level 13: optional resource preparation actions and per-invocation progress readers.
// Level 14: capabilities.ui.glyph (a one-colour mark the host draws in the
// text colour, beside the tile icon).
// Level 15: request.privacy (the incognito level of a call). It is not a
// manifest field: an add-on declares the level to receive it, see
// PrivacyFeatureLevel.
// Level 16: capabilities.toolDefinitions[].chatFiles (a write tool saves files
// into the folder of the chat that called it, with workspace.import).
// Level 17: capabilities.credentialHosts (the registry hosts that
// credentials.set may write).
// Level 18: capabilities.ui.setup (the page an administrator is sent to until
// the add-on says its setup is done).
// Level 19: typed events (see EventFeatureLevel): the lifecycle "occurred" and
// the icon, hint, fieldsVersion, fields, dynamicFields, setup, detect and
// minIntervalSeconds of capabilities.events[].
// Level 20: data (data.cache: folders of the data directory that a backup
// leaves out, see DataFeatureLevel).
// Level 21: what a tool does (toolDefinitions[].effects, output and
// idempotent), capabilities.subscribes with the events.deliver op, the
// idempotency key of a call (see ActionsFeatureLevel), and the setup items of
// an event of type resource or with a path.
// Level 22: capabilities.toolDefinitions[].execution.customProfiles (the
// provider runs profiles an administrator added).
// Level 23: librarySources.
// Level 24: several delegated agents (DelegationView.Agents and
// AgentRunRequest.AgentID) and the tools of each (DelegationAgentRef.Tools).
// Not a manifest field: an add-on declares the level to be given several
// agents, see DelegatedAgentsFeatureLevel.
// Level 25: tool.call, conversation.get and conversation.post. Not a manifest
// field, see ConversationToolsFeatureLevel.
// Level 26: inbox.post. Not a manifest field, see InboxFeatureLevel.
// Level 27: capabilities.delegation (agentSetup, agentRoles, notifyPurposes),
// with the purpose of connector.notify and the role of agent.run, see
// AgentSetupFeatureLevel.
// Level 28: agent runs that wait for a free place of their agent (agent.run
// and agent.result answer "waiting", with a place in line), and
// DelegationAgentRef.RunsAtOnce. Not a manifest field, see
// AgentRunWaitFeatureLevel.
// Level 29: workspace.export.chat and DelegationView.ChatExport, and the files
// of connector.notify and conversation.post with DelegationView.MessageFiles.
// Not a manifest field, see FileHandoffFeatureLevel.
// Level 30: capabilities.events[].recipients, detail and overdue (reminder
// sources) and the {dot.path} placeholders of a link, see
// RemindersFeatureLevel.
// Level 31: capabilities.ui.widgets (components a person may add to Home), see
// WidgetsFeatureLevel.
// Level 32: users.limit.set, users.limit.clear and users.limit.status. Not a
// manifest field, see UserLimitFeatureLevel.
// Level 33: capabilities.resources.agentDefault (an agent with no list may use
// every resource), and, not manifest fields, Request.AgentLimit,
// DelegationAgentRef.Limit, resources.register and resources.release, and
// NotifyRequest.ResourceID, see AgentScopeFeatureLevel.
// Level 34: p2p.relays.set, p2p.relays.credential.set,
// p2p.relays.credential.delete and p2p.status. Not a manifest field, see
// P2PRelaysFeatureLevel.
// Level 35: the key argument of workspace.materialize, which answers with the
// key of the content of the view. Not a manifest field, see
// ViewKeyFeatureLevel.
// Level 36: connectionId on delegation.get connections and connector.notify.
// Level 37: explicit group destinations on connector messages and actions.
// Level 38: opt-in notification defaults and scoped destinations.
// Level 39: portable data dependencies and reference selectors.
// Level 40: capabilities.delegation.runTools, see RunToolsFeatureLevel.
// Level 41: the connector op places. Not a manifest field, see
// ConnectorPlacesFeatureLevel.
// Level 42: Request.Requester. Not a manifest field, see
// RequesterFeatureLevel.
// Level 43: Request.Language. Not a manifest field, see
// LanguageFeatureLevel.
// Level 44: kind "theme" and capabilities.theme, a package with no
// executable that carries colours for the web UI, see ThemeFeatureLevel.
const HostFeatureLevel uint64 = 44

// NotificationDestinationsFeatureLevel lets an add-on target an approved
// destination within one delegated connection.
const NotificationDestinationsFeatureLevel uint64 = 38

// ConnectorGroupFeatureLevel lets connectors identify group conversations.
const ConnectorGroupFeatureLevel uint64 = 37

// NotifyConnectionFeatureLevel lets an add-on address one delegated connection.
const NotifyConnectionFeatureLevel uint64 = 36

// CustomProfilesFeatureLevel is the feature level of execution.customProfiles.
const CustomProfilesFeatureLevel uint64 = 22

// SetupPageFeatureLevel is the feature level of capabilities.ui.setup.
const SetupPageFeatureLevel uint64 = 18

// BaseFeatureLevel is the level of a manifest that sets no featureLevel.
const BaseFeatureLevel uint64 = 1

// MaxFeatureLevel bounds the featureLevel of a manifest.
const MaxFeatureLevel uint64 = 1000

// FeatureLevelRefusal is the refusal of an add-on that needs a newer feature
// level than the host has. Its text is meant for people.
type FeatureLevelRefusal struct{ Need, Host uint64 }

func (e *FeatureLevelRefusal) Error() string { return "needs a newer LocalAI" }

// EffectiveFeatureLevel is the level a host tuple stands for: an unset level
// is the base level.
func (h HostCompatibility) EffectiveFeatureLevel() uint64 {
	if h.FeatureLevel == 0 {
		return BaseFeatureLevel
	}
	return h.FeatureLevel
}

// RunsInWSL reports whether the executable of the package runs in WSL 2.
func (m Manifest) RunsInWSL() bool {
	return m.OSSettings != nil && m.OSSettings.Windows != nil && m.OSSettings.Windows.Execution == ExecutionWSL2
}

// RequiredFeatureLevel is the level the manifest declares, 1 when it sets none.
func (m Manifest) RequiredFeatureLevel() uint64 {
	if m.FeatureLevel == 0 {
		return BaseFeatureLevel
	}
	return m.FeatureLevel
}

// usedFeatureLevel is the lowest level that holds every optional field the
// manifest uses.
func (m Manifest) usedFeatureLevel() uint64 {
	if m.Kind != "" || m.Capabilities.Theme != nil {
		return ThemeFeatureLevel
	}
	if d := m.Capabilities.Delegation; d != nil && d.RunTools != "" {
		return RunToolsFeatureLevel
	}
	if m.Data != nil && m.Data.Portable != nil {
		return PortableFeatureLevel
	}
	if r := m.Capabilities.Resources; r != nil && r.AgentDefault != "" {
		return AgentScopeFeatureLevel
	}
	if u := m.Capabilities.UI; u != nil && u.Widgets != nil {
		return WidgetsFeatureLevel
	}
	if slices.ContainsFunc(m.Capabilities.Events, func(d EventDeclaration) bool { return d.usesReminders() || d.usesLinkPaths() }) {
		return RemindersFeatureLevel
	}
	if m.Capabilities.Delegation != nil {
		return AgentSetupFeatureLevel
	}
	if m.LibrarySources != nil {
		return 23
	}
	for _, d := range m.Capabilities.ToolDefinitions {
		if d.Execution != nil && d.Execution.CustomProfiles {
			return CustomProfilesFeatureLevel
		}
	}
	if len(m.Capabilities.Subscribes) > 0 || slices.ContainsFunc(m.Capabilities.ToolDefinitions, ToolDefinition.usesActionDeclarations) || m.usesSetupActions() {
		return ActionsFeatureLevel
	}
	if m.Data != nil {
		return DataFeatureLevel
	}
	if m.usesTypedEvents() {
		return EventFeatureLevel
	}
	if u := m.Capabilities.UI; u != nil && u.Setup != "" {
		return SetupPageFeatureLevel
	}
	if len(m.Capabilities.CredentialHosts) > 0 {
		return CredentialHostsFeatureLevel
	}
	if slices.ContainsFunc(m.Capabilities.ToolDefinitions, func(d ToolDefinition) bool { return d.ChatFiles }) {
		return 16
	}
	if u := m.Capabilities.UI; u != nil && u.Glyph != "" {
		return 14
	}
	for _, d := range m.Capabilities.ToolDefinitions {
		if d.Preparation != nil || d.Progress {
			return 13
		}
	}
	if len(m.Capabilities.Events) > 0 || m.usesConnectorActions() {
		return 12
	}
	for _, d := range m.Capabilities.ToolDefinitions {
		if d.Deferred {
			return 11
		}
	}
	if m.OSSettings != nil {
		return 10
	}
	if m.Capabilities.ModelSearch != nil {
		return 9
	}
	if m.usesClientTail() {
		return 8
	}
	if m.Capabilities.Client != nil {
		return 7
	}
	if p := m.Capabilities.ExecutionProvider; p != nil && p.Jobs != nil {
		return 6
	}
	if m.usesToolOnly() {
		return 5
	}
	if m.usesSetup() {
		return 4
	}
	if m.Capabilities.OwnerData {
		return 3
	}
	if r := m.Capabilities.Resources; r != nil && (r.AgentScoped || r.NounPlural != "") {
		return 2
	}
	for _, t := range m.I18n {
		if t.Resources != nil {
			return 2
		}
	}
	return BaseFeatureLevel
}

// usesClientTail reports whether a client route ends in a wildcard tail.
func (m Manifest) usesClientTail() bool {
	if c := m.Capabilities.Client; c != nil {
		for _, r := range c.Routes {
			if strings.HasSuffix(r.Path, "...}") {
				return true
			}
		}
	}
	return false
}

// usesToolOnly reports whether a connector kind declares toolOnly.
func (m Manifest) usesToolOnly() bool {
	if c := m.Capabilities.Connector; c != nil {
		for _, k := range c.Kinds {
			if k.ToolOnly {
				return true
			}
		}
	}
	return false
}

type HostCompatibility struct {
	Host       uint64 `json:"host"`
	API        uint64 `json:"api"`
	Protocol   uint64 `json:"protocol"`
	SDK        uint64 `json:"sdk"`
	DataFormat uint64 `json:"dataFormat"`
	// FeatureLevel is the feature level of the host; 0 means the base level.
	FeatureLevel uint64 `json:"featureLevel,omitempty"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
}
type Manifest struct {
	// LibrarySources requests fixed libraries at signed-file installation only.
	LibrarySources json.RawMessage `json:"librarySources,omitempty"`
	SchemaVersion  int             `json:"schemaVersion"`
	ID             string          `json:"id"`
	Version        string          `json:"version"`
	// Kind is absent for an add-on that runs, or "theme" for a package of
	// colour data that has no executable (feature level 44).
	Kind       string `json:"kind,omitempty"`
	Executable string `json:"executable,omitempty"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	// OSSettings is absent for an executable that runs natively on OS and Arch
	// with no OS-specific setting (feature level 10). With
	// osSettings.windows.execution "wsl2", OS and Arch are those of the Windows
	// host the package installs on, and the executable is a linux/amd64
	// program that runs in WSL 2.
	OSSettings *OSSettings  `json:"osSettings,omitempty"`
	Host       VersionRange `json:"host"`
	API        VersionRange `json:"api"`
	Protocol   VersionRange `json:"protocol"`
	DataFormat VersionRange `json:"dataFormat"`
	// FeatureLevel is the feature level the manifest needs from the host. It is
	// optional and defaults to 1. A manifest that uses a field of a higher
	// level must say so; a host with a lower level refuses it with a plain
	// reason. A host that predates the field refuses the manifest as it
	// refuses any unknown field.
	FeatureLevel uint64 `json:"featureLevel,omitempty"`
	// LaunchMode is absent or "always": the owner starts the addon while it is
	// enabled. "on-demand" is reserved and rejected until it is implemented.
	LaunchMode   string       `json:"launchMode,omitempty"`
	Capabilities Capabilities `json:"capabilities"`
	// Setup says in one short phrase what the person needs before the add-on
	// works, such as "a bot token from @BotFather". It is plain text, one
	// string or a map of language tag to string, at most MaxSetupChars
	// characters (feature level 4). A connector kind has its own setup in
	// ConnectorKind.Setup; this one is for an add-on that has no kind.
	Setup *Localized `json:"setup,omitempty"`
	// I18n translates the text that the host shows for the manifest, by
	// language tag (see i18n.go). It is optional under api 2. A host that
	// does not know the field refuses the manifest as it refuses any unknown
	// field. The English fields remain the source and the fallback. The title
	// and description of the add-on are translated by the language maps of
	// ui.title and ui.description.
	I18n map[string]Translation `json:"i18n,omitempty"`
	// Data describes the data directory: the cache folders a backup leaves
	// out (see datapaths.go). Feature level 13.
	Data *DataSettings `json:"data,omitempty"`
}
type Capabilities struct {
	Service bool     `json:"service,omitempty"`
	Tools   []string `json:"tools,omitempty"`
	// ToolDefinitions describe the tools a model may call: the schema of the
	// arguments and the host authority of each. A declared tool without a
	// definition is not offered to models.
	ToolDefinitions []ToolDefinition `json:"toolDefinitions,omitempty"`
	// Actions says that a tool of the kind action is declared. The host starts
	// no manifest that declares one without it, so reading the capabilities is
	// enough to know that an add-on can change things without a confirmation.
	Actions bool `json:"actions,omitempty"`
	// OwnerData says that the tools keep the owner's own data in the add-on
	// (a calendar, say) without a credential or a resource list. A tool of
	// another kind than read then changes the owner's data on the word of
	// whoever is talking, so a messaging chat holds it to the tools.write
	// permission (see ToolPermission). Level 3.
	OwnerData bool `json:"ownerData,omitempty"`
	// AdminTools are tools that only the host's own UI-only resource
	// management endpoints may run. They are never in Tools, never have a
	// tool definition and never reach a model, a proposal, a typed dispatch
	// or an agent: the declared-tool rule of those paths reads Tools only.
	AdminTools []string `json:"adminTools,omitempty"`
	// Resources says which tools the UI-only resource management endpoints
	// use for this add-on's resources (create, rename, inspect, delete).
	Resources *ResourceTools `json:"resources,omitempty"`
	// Undo says that the add-on keeps a change set for the writes a chat
	// makes at once and answers the host's undo calls (see undo.go). It is a
	// promise about storage only: the add-on's tools stay as declared.
	Undo bool `json:"undo,omitempty"`
	// Connector says that the add-on carries the messages of a messaging
	// platform (see connector.go). It needs no tool.
	Connector *ConnectorCapability `json:"connector,omitempty"`
	// SkillDefinitions are the skills the package ships under skills/ (see
	// skills.go). The chat's skill index offers them while the add-on runs.
	SkillDefinitions []SkillDefinition `json:"skillDefinitions,omitempty"`
	UI               *UI               `json:"ui,omitempty"`
	// Theme is the colour data of a theme add-on (see theme.go).
	Theme             *ThemeData         `json:"theme,omitempty"`
	ExecutionProvider *ExecutionProvider `json:"executionProvider,omitempty"`
	HostOperations    *HostOperations    `json:"hostOperations,omitempty"`
	// Network declares the network policy of the commands the add-on runs
	// (see network.go). It attaches the network-policy host control.
	Network *NetworkCapability `json:"network,omitempty"`
	// ContextFiles name small index files of the user's home that the host
	// loads into the prompt of a chat (see contextfiles.go).
	ContextFiles []ContextFile `json:"contextFiles,omitempty"`
	// UserSettings declare the choices that each person makes for the add-on
	// (see usersettings.go). The host keeps the answers and validates them.
	UserSettings []UserSetting `json:"userSettings,omitempty"`
	// Provides says which provider slots of the host the add-on can serve (see
	// providerslots.go). The person picks one provider per slot; the add-on's
	// context files and skills count only while it is the one picked.
	Provides []ProviderDeclaration `json:"provides,omitempty"`
	// ModelSearch describes the source of an add-on that provides the
	// model-search slot (see modelsearch.go). Feature level 9.
	ModelSearch *ModelSearch `json:"modelSearch,omitempty"`

	// Credentials declare the secret that the host keeps for the person and
	// hands to each call (see credentials.go). It needs a connector
	// kind that holds the binding.
	Credentials []CredentialSlot `json:"credentials,omitempty"`

	// Client declares the routes that a paired client may call (see
	// client.go). It needs the service capability and feature level 7.
	Client *ClientCapability `json:"client,omitempty"`

	// Events declare the event types the add-on reports with the
	// events.emit host operation (see events.go). Feature level 12.
	Events []EventDeclaration `json:"events,omitempty"`

	// CredentialHosts are the registry hosts for which the add-on asks to set
	// a username and password with credentials.set, as host or host:port
	// names. An administrator's approval of the operation covers these hosts
	// only. Feature level 17.
	CredentialHosts []string `json:"credentialHosts,omitempty"`

	// Subscribes lists the event types of other add-ons that this add-on
	// reacts to (see eventsubscribe.go). The host delivers them with the op
	// events.deliver of the /events route. Feature level 21.
	Subscribes []EventSubscription `json:"subscribes,omitempty"`

	// Delegation declares what the add-on suggests for the agent that works
	// for it, the roles of its delegated agents and the purposes of its
	// messages (see agentsetup.go). Feature level 27.
	Delegation *DelegationCapability `json:"delegation,omitempty"`
}

// ResourceTools maps the host's UI-only resource management operations to
// tool names of the add-on. Every field is optional; an operation without a
// tool is not offered for the add-on.
type ResourceTools struct {
	// Noun is the singular word for one resource in the UI, such as database.
	Noun string `json:"noun,omitempty"`
	// NounPlural is the plural of Noun, such as databases. It is optional and
	// needs feature level 2; without it the UI uses the noun alone. A
	// translation of both words is under i18n.<language>.resources.
	NounPlural string `json:"nounPlural,omitempty"`
	// AgentScoped opts the add-on in to per-agent resource lists: a saved
	// agent then names the resources it may use and the mode of each, and the
	// host enforces the list on every tool call that takes a resource. It
	// needs feature level 2 and a List mapping, because the host builds the
	// choices from the list tool.
	AgentScoped bool `json:"agentScoped,omitempty"`
	// AgentDefault says what an agent with no list of this add-on gets. The
	// only value is "all": the agent may then use every resource. Empty keeps
	// the rule that no list means no resource. A list always limits. It needs
	// AgentScoped and feature level 33.
	AgentDefault string `json:"agentDefault,omitempty"`
	// Create is a tool of Tools whose definition has the kind create.
	Create string `json:"create,omitempty"`
	// Rename is a tool of Tools whose definition has the kind schema and takes
	// a name argument.
	Rename string `json:"rename,omitempty"`
	// Inspect is a tool of Tools whose definition has the kind read. Its
	// result is an object with a name string; the host shows it as the
	// display name of the resource.
	Inspect string `json:"inspect,omitempty"`
	// Delete is a tool of AdminTools that removes the resource and its
	// backing data. It is reachable only from the UI-only delete endpoint.
	Delete string `json:"delete,omitempty"`
	// List asks the host for a read tool that lists the resources the caller
	// may use (see ResourceList).
	List *ResourceList `json:"list,omitempty"`
}

// MaxAdminTools bounds capabilities.adminTools.
const MaxAdminTools = 4

// ResourceExistsTool is the read tool an add-on declares to say whether the
// backing of one of its resources exists.
const ResourceExistsTool = "resource-exists"

// validateResourceTools checks AdminTools and Resources against the declared
// tools and their definitions.
func validateResourceTools(c Capabilities) error {
	if len(c.AdminTools) > MaxAdminTools || !uniqueIDs(c.AdminTools) {
		return fmt.Errorf("invalid admin tools")
	}
	declared := map[string]bool{}
	for _, t := range c.Tools {
		declared[t] = true
	}
	for _, t := range c.AdminTools {
		if declared[t] {
			return fmt.Errorf("admin tool %q is also a model tool", t)
		}
	}
	kinds := map[string]string{}
	for _, d := range c.ToolDefinitions {
		kinds[d.Name] = d.Kind
	}
	r := c.Resources
	if r == nil {
		if len(c.AdminTools) > 0 {
			return fmt.Errorf("admin tools need a resources mapping")
		}
		return nil
	}
	if r.Create == "" && r.Rename == "" && r.Inspect == "" && r.Delete == "" && r.List == nil {
		return fmt.Errorf("empty resources mapping")
	}
	if r.Noun != "" && !plainText(r.Noun, 40) {
		return fmt.Errorf("invalid resource noun")
	}
	if r.NounPlural != "" && (r.Noun == "" || !plainText(r.NounPlural, 40)) {
		return fmt.Errorf("invalid resource plural noun")
	}
	if r.AgentScoped && r.List == nil {
		return fmt.Errorf("agentScoped resources need a list mapping")
	}
	if r.AgentDefault != "" && (r.AgentDefault != AgentDefaultAll || !r.AgentScoped) {
		return fmt.Errorf("agentDefault must be %q and needs agentScoped", AgentDefaultAll)
	}
	for _, want := range []struct{ name, kind, label string }{
		{r.Create, ToolKindCreate, "create"}, {r.Rename, ToolKindSchema, "rename"}, {r.Inspect, ToolKindRead, "inspect"},
	} {
		if want.name == "" {
			continue
		}
		if !declared[want.name] || kinds[want.name] != want.kind {
			return fmt.Errorf("resources %s must name a declared tool of kind %s", want.label, want.kind)
		}
	}
	if (r.Create != "" || r.Delete != "") && !declared[ResourceExistsTool] {
		// The host settles an interrupted creation or deletion only on an
		// explicit answer of this tool. Without it a missing answer would be
		// read as a missing backing and its record dropped over live data.
		return fmt.Errorf("resources that are created or deleted must declare the %s tool", ResourceExistsTool)
	}
	if r.Delete == "" {
		if len(c.AdminTools) > 0 {
			return fmt.Errorf("admin tool is not mapped")
		}
		return nil
	}
	if len(c.AdminTools) != 1 || c.AdminTools[0] != r.Delete {
		return fmt.Errorf("resources delete must name the one admin tool")
	}
	return nil
}

type UI struct {
	HomeCommands []HomeCommand `json:"homeCommands,omitempty"`
	ModelActions []ModelAction `json:"modelActions,omitempty"`
	Entry        string        `json:"entry"`
	CSS          []string      `json:"css,omitempty"`
	SDK          VersionRange  `json:"sdk"`
	Pages        []string      `json:"pages,omitempty"`
	Navigation   []string      `json:"navigation,omitempty"`
	// ChatActions are the chat actions: a bare identifier (inert) or a full
	// declaration with label, icon, placement and target.
	ChatActions []ChatAction `json:"chatActions,omitempty"`
	// Slots place exported components in closed host slots. Renderers draw
	// the approval card or the result of one of the addon's own tools.
	Slots     []SlotContribution `json:"slots,omitempty"`
	Renderers []Renderer         `json:"renderers,omitempty"`
	// Widgets are components a person may add to Home (see widgets.go).
	// Feature level 31.
	Widgets []Widget `json:"widgets,omitempty"`
	// Controls are host controls the add-on asks the host to draw for it, by
	// ID from HostControls (see hostcontrols.go). The host draws them with its
	// own components and settings, and only those EntitledControls admits.
	Controls []string `json:"controls,omitempty"`
	// MainPage is the route the Apps surface opens. It must be one of Pages;
	// without it the addon has no Open action.
	MainPage string `json:"mainPage,omitempty"`
	// Setup is the page an administrator is sent to from the home page until
	// the add-on calls setup.complete. It must be one of Pages, so it can only
	// name a page of this add-on, and works only with a setup. grant. Feature
	// level 18.
	Setup string `json:"setup,omitempty"`
	// Icon is a packaged immutable image, never a URL.
	Icon string `json:"icon,omitempty"`
	// Glyph is an optional packaged image of the icon's mark alone: one
	// colour on a transparent canvas. The host uses its alpha as a mask and
	// draws it in the text colour, where a coloured tile would not fit (a chat
	// composer button). Feature level 14.
	Glyph string `json:"glyph,omitempty"`
	// Title and Description are plain text, either one string or a map of
	// BCP 47 language tag to string.
	Title       *Localized `json:"title,omitempty"`
	Description *Localized `json:"description,omitempty"`
}

// Localized is plain text that is either one string or a map of language tag
// to string. Exactly one of Text and ByLanguage is set.
type Localized struct {
	Text       string
	ByLanguage map[string]string
}

func (l Localized) MarshalJSON() ([]byte, error) {
	if l.ByLanguage != nil {
		return json.Marshal(l.ByLanguage)
	}
	return json.Marshal(l.Text)
}
func (l *Localized) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	var out Localized
	switch {
	case len(b) > 0 && b[0] == '"':
		if e := json.Unmarshal(b, &out.Text); e != nil {
			return e
		}
	case len(b) > 0 && b[0] == '{':
		out.ByLanguage = map[string]string{}
		if e := json.Unmarshal(b, &out.ByLanguage); e != nil {
			return e
		}
	default:
		return fmt.Errorf("localized text must be a string or a language map")
	}
	*l = out
	return nil
}

var namespace = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
var immutableVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[a-z][a-z0-9-]*(\.[a-z0-9-]+)*)?$`)
var assetPath = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

// reservedAddonIDs are the first path segments the host itself serves under
// /api/addons/. An add-on ID shares that position (/api/addons/<id>/assets/...),
// so an add-on with one of these IDs would have its asset URLs captured by the
// host route of the same name. A test derives the registered segments from the
// real routes and requires each to be listed here.
var reservedAddonIDs = []string{"apps", "proposals", "artifacts", "resources", "conversations", "dispatch", "relay", "catalog", "icon", "assets", "installed", "sources", "builtin", "pins", "host-grants", "files", "trusted-publishers", "recovery"}

// ReservedAddonIDs returns a copy of the reserved add-on IDs.
func ReservedAddonIDs() []string { return append([]string(nil), reservedAddonIDs...) }

// ReservedAddonID reports whether id is a path segment the host serves.
func ReservedAddonID(id string) bool {
	for _, r := range reservedAddonIDs {
		if r == id {
			return true
		}
	}
	return false
}

// ValidAddonID reports whether id is a well-formed add-on ID that no host
// route uses.
func ValidAddonID(id string) bool { return namespace.MatchString(id) && !ReservedAddonID(id) }

func relativePath(s string) bool {
	return s != "" && s != "." && s != ".." && assetPath.MatchString(s) && !strings.HasPrefix(s, "/") && path.Clean(s) == s && !strings.HasPrefix(s, "../")
}
func uniqueIDs(ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		if !namespace.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := strictJSON(data, &m, DefaultLimits().ManifestBytes); err != nil {
		return m, err
	}
	// A raw tool schema is kept as the bytes a JSON encoder writes for it:
	// compact, with HTML-significant characters escaped. The supervisor sends
	// the manifest's capabilities to the addon and compares what the addon
	// echoes with deep equality, so a schema held with the indentation of the
	// file would never match its own echo.
	for i := range m.Capabilities.ToolDefinitions {
		c, err := json.Marshal(m.Capabilities.ToolDefinitions[i].InputSchema)
		if err != nil {
			return m, fmt.Errorf("invalid tool schema")
		}
		m.Capabilities.ToolDefinitions[i].InputSchema = c
	}
	// The examples of event fields are raw JSON too, echoed the same way.
	for i := range m.Capabilities.Events {
		if err := compactEventExamples(m.Capabilities.Events[i].Fields); err != nil {
			return m, err
		}
	}
	// Parsing validates intrinsic constraints without imposing this machine's platform.
	h := HostCompatibility{Host: m.Host.Min, API: m.API.Min, Protocol: m.Protocol.Min, DataFormat: m.DataFormat.Min, FeatureLevel: m.RequiredFeatureLevel(), OS: m.OS, Arch: m.Arch}
	if m.Capabilities.UI != nil {
		h.SDK = m.Capabilities.UI.SDK.Min
	}
	return m, ValidateManifest(m, h)
}
func ValidateManifest(m Manifest, h HostCompatibility) error {
	if ReservedAddonID(m.ID) {
		return fmt.Errorf("add-on ID %q is reserved for a host route", m.ID)
	}
	if m.SchemaVersion != SchemaVersion || !namespace.MatchString(m.ID) || !immutableVersion.MatchString(m.Version) || !(relativePath(m.Executable) || (m.IsTheme() && m.Executable == "")) {
		return fmt.Errorf("invalid manifest identity, version or executable")
	}
	// on-demand is reserved: accepting it would promise behavior the owner does
	// not implement, so every value but the default is refused at install.
	if m.LaunchMode != "" && m.LaunchMode != LaunchModeAlways {
		return fmt.Errorf("unsupported launch mode")
	}
	// A theme is data and fits every platform (validateTheme checks its own).
	if !namespace.MatchString(m.OS) || !namespace.MatchString(m.Arch) || (!m.IsTheme() && (m.OS != h.OS || m.Arch != h.Arch)) {
		return fmt.Errorf("incompatible platform")
	}
	if err := m.OSSettings.validate(m.OS, m.Arch); err != nil {
		return err
	}
	if !m.API.isHostAPI() {
		return fmt.Errorf("the manifest must declare api {\"min\": %d, \"max\": %d}", HostAPIVersion, HostAPIVersion)
	}
	if !m.Host.accepts(h.Host) || !m.API.accepts(h.API) || !m.Protocol.accepts(h.Protocol) || !m.DataFormat.accepts(h.DataFormat) {
		return fmt.Errorf("incompatible host, API, protocol or data format")
	}
	if m.FeatureLevel > MaxFeatureLevel {
		return fmt.Errorf("invalid featureLevel")
	}
	if e := m.validateCredentialHosts(); e != nil {
		return e
	}
	if used := m.usedFeatureLevel(); m.RequiredFeatureLevel() < used {
		return fmt.Errorf("the manifest uses a field of feature level %d and must declare featureLevel %d", used, used)
	}
	if need := m.RequiredFeatureLevel(); need > h.EffectiveFeatureLevel() {
		return &FeatureLevelRefusal{Need: need, Host: h.EffectiveFeatureLevel()}
	}
	if e := m.validateTheme(); e != nil {
		return e
	}
	if m.IsTheme() {
		return nil
	}
	if e := m.Data.validate(); e != nil {
		return e
	}
	c := m.Capabilities
	if (!c.Service && len(c.Tools) == 0 && c.UI == nil && c.Connector == nil) || !uniqueIDs(c.Tools) {
		return fmt.Errorf("invalid capabilities")
	}
	for _, d := range c.ToolDefinitions {
		if d.Preparation != nil && slices.Contains(c.AdminTools, d.Name) {
			return fmt.Errorf("tool %s: an administrator tool cannot serve preparation", d.Name)
		}
		if d.Kind == ToolKindAction && !c.Actions {
			return fmt.Errorf("tool %s is an action tool but the add-on does not declare actions", d.Name)
		}
	}
	jobsTool := ""
	if p := c.ExecutionProvider; p != nil && p.Jobs != nil {
		jobsTool = p.Jobs.Tool
	}
	if e := validateToolDefinitionsFor(c.ToolDefinitions, c.Tools, len(c.Credentials) > 0, jobsTool); e != nil {
		return e
	}
	if e := validateExtensions(c); e != nil {
		return e
	}
	if e := c.Network.validate(m); e != nil {
		return e
	}
	if e := validateContextFiles(m); e != nil {
		return e
	}
	if e := validateEvents(m.ID, c); e != nil {
		return e
	}
	if e := validateSubscriptions(m.ID, c, m); e != nil {
		return e
	}
	if e := validateUserSettings(c.UserSettings); e != nil {
		return e
	}
	if e := validateDelegation(c); e != nil {
		return e
	}
	if e := validateApprovalSettings(c.ToolDefinitions, c.UserSettings, len(c.Credentials) > 0); e != nil {
		return e
	}
	if e := validateProvides(c); e != nil {
		return e
	}
	if e := validateModelSearch(m); e != nil {
		return e
	}
	if e := validateResourceTools(c); e != nil {
		return e
	}
	if e := validateCredentials(c); e != nil {
		return e
	}
	if e := validateResourceList(c); e != nil {
		return e
	}
	if e := validateConnector(c.Connector, c.UI); e != nil {
		return e
	}
	if e := validateClient(c.Client, c.Service); e != nil {
		return e
	}
	if e := validateSkillDefinitions(m.ID, c.SkillDefinitions); e != nil {
		return e
	}
	if m.Setup != nil && !m.Setup.valid(MaxSetupChars) {
		return fmt.Errorf("invalid setup text")
	}
	if e := validateI18n(m); e != nil {
		return e
	}
	if u := c.UI; u != nil {
		if u.SDK.Min > 0 && u.SDK.Max >= u.SDK.Min && !u.SDK.accepts(h.SDK) {
			return &SDKRefusal{Min: u.SDK.Min, Max: u.SDK.Max, Host: h.SDK}
		}
		if !relativePath(u.Entry) || !u.SDK.accepts(h.SDK) || !uniqueIDs(u.Pages) || !uniqueIDs(u.Navigation) {
			return fmt.Errorf("invalid or incompatible UI")
		}
		if u.Setup != "" && !slices.Contains(u.Pages, u.Setup) {
			return fmt.Errorf("ui.setup must be one of ui.pages")
		}
		seen := map[string]bool{u.Entry: true}
		for _, css := range u.CSS {
			if !relativePath(css) || seen[css] {
				return fmt.Errorf("invalid UI asset")
			}
			seen[css] = true
		}
		if u.Icon != "" {
			if !ValidIconPath(u.Icon) || seen[u.Icon] {
				return fmt.Errorf("invalid UI icon")
			}
			seen[u.Icon] = true
		}
		if u.Glyph != "" {
			if !ValidGlyphPath(u.Glyph) || seen[u.Glyph] {
				return fmt.Errorf("invalid UI glyph")
			}
		}
		if u.Title != nil && !u.Title.valid(MaxTitleChars) || u.Description != nil && !u.Description.valid(MaxDescriptionChars) {
			return fmt.Errorf("invalid UI title or description")
		}
		pages := map[string]bool{}
		for _, p := range u.Pages {
			pages[p] = true
		}
		if u.MainPage != "" && !pages[u.MainPage] {
			return fmt.Errorf("main page requires declared page")
		}
		for _, n := range u.Navigation {
			if !pages[n] {
				return fmt.Errorf("navigation requires declared page")
			}
		}
		if e := validateContributions(u, c.Tools); e != nil {
			return e
		}
		if e := validateWidgets(u.Widgets); e != nil {
			return e
		}
		if e := validateControls(u.Controls); e != nil {
			return e
		}
	}
	return nil
}

var languageTag = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// ValidIconPath reports whether p is a package-relative path of an allowed
// image type. A URL, an absolute path and a traversal never are.
func ValidIconPath(p string) bool {
	return len(p) <= maxAssetPath && IconTypes[strings.ToLower(path.Ext(p))] != "" && relativePath(p)
}

// ValidGlyphPath reports whether p is a package-relative path of an image
// type with alpha. A URL, an absolute path and a traversal never are.
func ValidGlyphPath(p string) bool {
	return len(p) <= maxAssetPath && GlyphTypes[strings.ToLower(path.Ext(p))] != "" && relativePath(p)
}

// ValidPlainText reports whether s is non-empty display text of at most max
// characters with no markup, control characters or direction overrides.
func ValidPlainText(s string, max int) bool { return plainText(s, max) }

// ValidName reports whether s is a page, tool or addon identifier.
func ValidName(s string) bool { return namespace.MatchString(s) }

// plainText accepts text that cannot carry markup, control characters or
// direction overrides, within max characters.
func plainText(s string, max int) bool {
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || n == 0 || n > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r == '<' || r == '>' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func (l Localized) valid(max int) bool {
	if l.ByLanguage == nil {
		return plainText(l.Text, max)
	}
	if l.Text != "" || len(l.ByLanguage) == 0 || len(l.ByLanguage) > MaxLanguages {
		return false
	}
	seen := map[string]bool{}
	for tag, text := range l.ByLanguage {
		key := strings.ToLower(tag)
		if len(tag) > 35 || !languageTag.MatchString(tag) || seen[key] || !plainText(text, max) {
			return false
		}
		seen[key] = true
	}
	return true
}

// Default is the text a caller that does not choose a language gets: the
// plain string, else the English entry, else the first tag in sorted order.
func (l Localized) Default() string {
	if l.ByLanguage == nil {
		return l.Text
	}
	if t, ok := l.ByLanguage["en"]; ok {
		return t
	}
	best := ""
	for tag := range l.ByLanguage {
		if best == "" || tag < best {
			best = tag
		}
	}
	return l.ByLanguage[best]
}

// strictJSON rejects duplicate keys as well as unknown fields. The token walk
// also bounds nesting before the standard decoder materializes wire values.
func strictJSON(b []byte, v any, max int64) error {
	if int64(len(b)) > max || len(bytes.TrimSpace(b)) == 0 || bytes.TrimSpace(b)[0] != '{' {
		return fmt.Errorf("invalid or oversized JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := walkJSON(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("trailing JSON")
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
func walkJSON(d *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("JSON nesting exceeds limit")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			key, e := d.Token()
			if e != nil {
				return e
			}
			k, ok := key.(string)
			if !ok || seen[k] {
				return fmt.Errorf("duplicate JSON key")
			}
			seen[k] = true
			if e = walkJSON(d, depth+1); e != nil {
				return e
			}
		}
	case '[':
		for d.More() {
			if e := walkJSON(d, depth+1); e != nil {
				return e
			}
		}
	default:
		return fmt.Errorf("invalid delimiter")
	}
	_, err = d.Token()
	return err
}

// usesSetupActions reports whether a setup item of an event uses a field of
// ActionsFeatureLevel.
func (m Manifest) usesSetupActions() bool {
	for _, d := range m.Capabilities.Events {
		if slices.ContainsFunc(d.Setup, EventSetup.usesActions) {
			return true
		}
	}
	return false
}
