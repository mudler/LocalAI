// The panel of each kind of step, by kind. Kept apart from registry.js, so
// the models load in a node test without JSX.
import StartPanel from './start/Panel'
import AgentPanel from './agent/Panel'
import AddonPanel from './addon/Panel'
import PathsPanel from './paths/Panel'
import FilterPanel from './filter/Panel'
import ExtractorPanel from './extractor/Panel'
import DecisionPanel from './decision/Panel'
import SendPanel from './send/Panel'
import InboxPanel from './inbox/Panel'
import RemindPanel from './remind/Panel'

export const PANELS = { start: StartPanel, agent: AgentPanel, addon: AddonPanel, paths: PathsPanel, filter: FilterPanel, extractor: ExtractorPanel, decision: DecisionPanel, send: SendPanel, inbox: InboxPanel, remind: RemindPanel }
