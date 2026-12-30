package advisorylock

// Advisory lock keys for distributed coordination via PostgreSQL.
// These keys are global across the database — avoid collisions with
// other applications sharing the same PostgreSQL instance.
const (
	// 100, 101 and 102 were the cron scheduler, the stale node cleanup and the
	// gallery dedup of earlier releases. Nothing takes them now; do not reuse
	// them while an older frontend can still run in the same database.

	// KeyAgentScheduler elects the one frontend that removes the agent jobs
	// whose retention has passed.
	KeyAgentScheduler      int64 = 103
	KeyHealthCheck         int64 = 104
	KeySchemaMigrate       int64 = 105
	KeyBackendUpgradeCheck int64 = 106
	KeyStateReconciler     int64 = 107
	// KeyFailoverProber elects the one frontend that probes failover
	// targets, decides chains and preloads warm targets.
	KeyFailoverProber int64 = 108
	// KeyAddonPinSweep elects the one frontend that expires the pins of
	// removed add-ons.
	KeyAddonPinSweep int64 = 109
	// KeyChatsReaper elects the one frontend that ends the chat turns whose
	// frontend stopped beating.
	KeyChatsReaper int64 = 110
	// KeyChatsTriggers elects the one frontend that runs the triggers of the
	// chats. It is held for as long as the frontend lives.
	KeyChatsTriggers int64 = 111
	// KeyChatsConnectors elects the one frontend that polls the bots of the chat
	// connectors. It is held for as long as the frontend lives.
	KeyChatsConnectors int64 = 112
	// KeyChatsConvert makes one frontend at a time convert the data of the old
	// chat, agents and skills. It is held for the length of one conversion.
	KeyChatsConvert int64 = 113
	// KeyChatsEgressPrune elects the one frontend that removes the lines of
	// the Sandbox network audit older than chats_egress_audit_days.
	KeyChatsEgressPrune int64 = 114
	// KeyChatsFileIndex elects the one frontend that reads the text of new
	// and changed documents in the chats' files. It is held for one pass.
	KeyChatsFileIndex int64 = 115
	// KeyChatsLoops elects the one frontend that fires the loops of the
	// chats. It is held for as long as the frontend lives.
	KeyChatsLoops int64 = 116
	// KeyOpenResponsesSweep elects the one frontend that ends the Open
	// Responses runs whose owner stopped renewing their lease and deletes the
	// expired ones.
	KeyOpenResponsesSweep int64 = 117
	// KeyRemotesRefresh elects the one frontend that refreshes the
	// remotes at startup. It is held for one pass, not for the life of the
	// frontend.
	KeyRemotesRefresh int64 = 118
	// KeyModelUpdateCheck elects the one frontend that checks the galleries
	// for updates of the installed models and writes the model digest. It is
	// held for one check.
	KeyModelUpdateCheck int64 = 119
	// 120 is reserved: it was the key of the removed change of carrier. Do not
	// give it to another lock.

	// KeyUpgradeRuns makes one frontend at a time start an upgrade run, so
	// two frontends never start two runs at once. It is held for one
	// admission, or for one removal of the finished runs beyond the
	// retention (tried, never waited for). Each run is then held by its runner on a key of its own,
	// KeyFromString("upgrade-run:" + id), for as long as it runs it.
	KeyUpgradeRuns int64 = 121
	// KeyPluginsRefresh elects the one frontend that refreshes the plugin
	// marketplaces and then deletes the plugin packages that no install
	// uses. It is held for one pass.
	KeyPluginsRefresh int64 = 122
	// KeyPromptCacheSync elects the one frontend that brings the workers up
	// to date with the disk prompt cache: the settings, the purges they
	// missed, and the pruning of the purge log. It is held for one pass.
	KeyPromptCacheSync int64 = 123
	// KeyWorkerHistory elects the one frontend that writes and cleans up the
	// stored history of the workers. It is held for as long as the frontend
	// lives.
	KeyWorkerHistory int64 = 124
	// KeyChatsHandover elects the one frontend that drives the handover jobs
	// of the chats. It is held for as long as the frontend lives.
	KeyChatsHandover int64 = 125
	// KeyPromptCacheStore elects the one frontend that sweeps the central
	// store of the prompt cache. It is held for one sweep.
	KeyPromptCacheStore int64 = 126
)
