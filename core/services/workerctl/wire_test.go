package workerctl_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

// Workers and controllers of different versions talk to each other during a
// rolling update, so the JSON field names and omitempty choices are a wire
// contract. These specs pin the exact bytes rather than a round trip, because
// a round trip still passes after a tag is renamed on both sides at once.
var _ = Describe("Control payload wire format", func() {
	DescribeTable("marshals to the pinned bytes",
		func(v any, expected string) {
			raw, err := json.Marshal(v)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(raw)).To(Equal(expected))
		},
		Entry("BackendInstallRequest, every field set", workerctl.BackendInstallRequest{
			Backend: "b", ModelID: "m", BackendGalleries: "g", URI: "u", Name: "n", Alias: "a",
			ReplicaIndex: 2, Force: true, OpID: "op",
		}, `{"backend":"b","model_id":"m","backend_galleries":"g","uri":"u","name":"n","alias":"a","replica_index":2,"force":true,"op_id":"op"}`),
		Entry("BackendInstallRequest, zero value", workerctl.BackendInstallRequest{}, `{"backend":""}`),

		Entry("BackendInstallReply, every field set", workerctl.BackendInstallReply{
			Success: true, Address: "h:1", Error: "e",
		}, `{"success":true,"address":"h:1","error":"e"}`),
		Entry("BackendInstallReply, zero value", workerctl.BackendInstallReply{}, `{"success":false}`),

		Entry("BackendUpgradeRequest, every field set", workerctl.BackendUpgradeRequest{
			Backend: "b", BackendGalleries: "g", URI: "u", Name: "n", Alias: "a", ReplicaIndex: 2, OpID: "op",
		}, `{"backend":"b","backend_galleries":"g","uri":"u","name":"n","alias":"a","replica_index":2,"op_id":"op"}`),
		Entry("BackendUpgradeRequest, zero value", workerctl.BackendUpgradeRequest{}, `{"backend":""}`),

		Entry("BackendUpgradeReply, every field set", workerctl.BackendUpgradeReply{
			Success: true, Error: "e", StoppedProcessKeys: []string{"k#0"}, ReportsStoppedProcesses: true,
		}, `{"success":true,"error":"e","stopped_process_keys":["k#0"],"reports_stopped_processes":true}`),
		Entry("BackendUpgradeReply, zero value", workerctl.BackendUpgradeReply{}, `{"success":false}`),

		Entry("BackendListRequest", workerctl.BackendListRequest{}, `{}`),

		Entry("BackendListReply, every field set", workerctl.BackendListReply{
			Backends: []workerctl.NodeBackendInfo{{
				Name: "n", IsSystem: true, IsMeta: true, Alias: "a", InstalledAt: "t", GalleryURL: "gu",
				Version: "v", URI: "u", Digest: "d",
			}},
			Error: "e",
		}, `{"backends":[{"name":"n","is_system":true,"is_meta":true,"alias":"a","installed_at":"t","gallery_url":"gu","version":"v","uri":"u","digest":"d"}],"error":"e"}`),
		Entry("BackendListReply, zero value", workerctl.BackendListReply{}, `{"backends":null}`),

		Entry("NodeBackendInfo, every field set", workerctl.NodeBackendInfo{
			Name: "n", IsSystem: true, IsMeta: true, Alias: "a", InstalledAt: "t", GalleryURL: "gu",
			Version: "v", URI: "u", Digest: "d",
		}, `{"name":"n","is_system":true,"is_meta":true,"alias":"a","installed_at":"t","gallery_url":"gu","version":"v","uri":"u","digest":"d"}`),
		Entry("NodeBackendInfo, zero value", workerctl.NodeBackendInfo{}, `{"name":"","is_system":false,"is_meta":false}`),

		Entry("BackendStopRequest, every field set", workerctl.BackendStopRequest{Backend: "b", Force: true},
			`{"backend":"b","force":true}`),
		Entry("BackendStopRequest, zero value", workerctl.BackendStopRequest{}, `{"backend":""}`),

		Entry("BackendStopReply, every field set", workerctl.BackendStopReply{
			Success: true, Error: "e", StoppedProcessKeys: []string{"k#0"}, ReportsStoppedProcesses: true,
		}, `{"success":true,"error":"e","stopped_process_keys":["k#0"],"reports_stopped_processes":true}`),
		Entry("BackendStopReply, zero value", workerctl.BackendStopReply{}, `{"success":false}`),

		Entry("ModelStopRequest, every field set", workerctl.ModelStopRequest{
			ModelName: "m", ProcessKey: "k", ExpectedAddress: "a", Force: true, ConfigRevision: "r",
		}, `{"model_name":"m","process_key":"k","expected_address":"a","force":true,"config_revision":"r"}`),
		Entry("ModelStopRequest, zero value", workerctl.ModelStopRequest{},
			`{"model_name":"","process_key":"","expected_address":""}`),

		Entry("ModelStopReply, every field set", workerctl.ModelStopReply{
			Matched: true, Freed: true, Terminated: true, ProcessKey: "k", Address: "a", Error: "e",
		}, `{"matched":true,"freed":true,"terminated":true,"process_key":"k","address":"a","error":"e"}`),
		Entry("ModelStopReply, zero value", workerctl.ModelStopReply{},
			`{"matched":false,"freed":false,"terminated":false,"process_key":""}`),

		Entry("BackendDeleteRequest", workerctl.BackendDeleteRequest{Backend: "b"}, `{"backend":"b"}`),

		Entry("BackendDeleteReply, every field set", workerctl.BackendDeleteReply{
			Success: true, Error: "e", StoppedProcessKeys: []string{"k#0"}, ReportsStoppedProcesses: true,
		}, `{"success":true,"error":"e","stopped_process_keys":["k#0"],"reports_stopped_processes":true}`),
		Entry("BackendDeleteReply, zero value", workerctl.BackendDeleteReply{}, `{"success":false}`),

		Entry("ModelUnloadRequest, every field set", workerctl.ModelUnloadRequest{ModelName: "m", Address: "a"},
			`{"model_name":"m","address":"a"}`),
		Entry("ModelUnloadRequest, zero value", workerctl.ModelUnloadRequest{}, `{"model_name":""}`),

		Entry("ModelUnloadReply, every field set", workerctl.ModelUnloadReply{Success: true, Error: "e"},
			`{"success":true,"error":"e"}`),
		Entry("ModelUnloadReply, zero value", workerctl.ModelUnloadReply{}, `{"success":false}`),

		Entry("ModelDeleteRequest", workerctl.ModelDeleteRequest{ModelName: "m"}, `{"model_name":"m"}`),

		Entry("ModelDeleteReply, every field set", workerctl.ModelDeleteReply{Success: true, Error: "e"},
			`{"success":true,"error":"e"}`),
		Entry("ModelDeleteReply, zero value", workerctl.ModelDeleteReply{}, `{"success":false}`),

		Entry("PromptCacheSyncRequest, every field set", workerctl.PromptCacheSyncRequest{
			Settings: &workerctl.PromptCacheSettings{
				Version: "v", Disabled: true, MaxSizeMiB: 1, TTLSeconds: 2, UserQuotaMiB: 3, MinTokens: 4,
				Shared: true, LowFreeMiB: 5, CriticalFreeMiB: 6, AuthOn: true, Users: 7,
			},
			Purges: []workerctl.PromptCachePurge{{Seq: 1, All: true, AgeMs: 9}, {Seq: 2, Model16: "m"}, {Seq: 3, NSIDs: []string{"n"}}},
		}, `{"settings":{"version":"v","disabled":true,"max_size_mib":1,"ttl_seconds":2,"user_quota_mib":3,"min_tokens":4,"shared":true,"low_free_mib":5,"critical_free_mib":6,"auth_on":true,"users":7},"purges":[{"seq":1,"all":true,"age_ms":9},{"seq":2,"model16":"m"},{"seq":3,"nsids":["n"]}]}`),
		Entry("PromptCacheSyncRequest, zero value", workerctl.PromptCacheSyncRequest{}, `{}`),
		Entry("PromptCacheSyncReply, every field set", workerctl.PromptCacheSyncReply{
			Success: true, Error: "e", Incarnation: "i", SettingsVersion: "v", PurgedThrough: 3, Files: 1, Bytes: 2,
		}, `{"success":true,"error":"e","incarnation":"i","settings_version":"v","purged_through":3,"files":1,"bytes":2}`),
		Entry("PromptCacheSyncReply, zero value", workerctl.PromptCacheSyncReply{}, `{"success":false}`),
		Entry("PromptCacheUsageRequest", workerctl.PromptCacheUsageRequest{}, `{}`),
		Entry("PromptCacheUsageReply, every field set", workerctl.PromptCacheUsageReply{
			Enabled: true, OffReason: "r", Usage: []byte(`{"bytes":1}`), Error: "e",
		}, `{"enabled":true,"off_reason":"r","usage":{"bytes":1},"error":"e"}`),
		Entry("PromptCacheUsageReply, zero value", workerctl.PromptCacheUsageReply{}, `{"enabled":false}`),
		Entry("ReclaimStatusRequest, zero value", workerctl.ReclaimStatusRequest{}, `{}`),
		Entry("ReclaimStatusRequest with an override", workerctl.ReclaimStatusRequest{Override: &workerctl.ReclaimOverride{Revision: 2, Models: &workerctl.ReclaimLimits{}}},
			`{"override":{"revision":2,"models":{}}}`),
		Entry("ReclaimStatusReply, zero value", workerctl.ReclaimStatusReply{}, `{"override_revision":0}`),
		Entry("ReclaimRunRequest, zero value", workerctl.ReclaimRunRequest{}, `{"category":"","dry_run":false}`),
		Entry("ReclaimRunReply, zero value", workerctl.ReclaimRunReply{}, `{"override_revision":0}`),

		Entry("ModelsRunningRequest", workerctl.ModelsRunningRequest{}, `{}`),

		Entry("ModelsRunningReply, every field set", workerctl.ModelsRunningReply{
			Models: []workerctl.RunningModelInfo{{ModelID: "m", ReplicaIndex: 1, Address: "a"}},
			Error:  "e",
		}, `{"models":[{"model_id":"m","replica_index":1,"address":"a"}],"error":"e"}`),
		Entry("ModelsRunningReply, zero value", workerctl.ModelsRunningReply{}, `{"models":null}`),

		Entry("RunningModelInfo, every field set", workerctl.RunningModelInfo{ModelID: "m", ReplicaIndex: 1, Address: "a"},
			`{"model_id":"m","replica_index":1,"address":"a"}`),
		Entry("RunningModelInfo, zero value", workerctl.RunningModelInfo{}, `{"model_id":"","replica_index":0}`),

		Entry("BackendInstallProgressEvent, every field set", workerctl.BackendInstallProgressEvent{
			OpID: "op", NodeID: "n", Backend: "b", FileName: "f", Current: "1 MB", Total: "2 MB",
			Percentage: 19.6, Phase: workerctl.PhaseDownloading,
		}, `{"op_id":"op","node_id":"n","backend":"b","file_name":"f","current":"1 MB","total":"2 MB","percentage":19.6,"phase":"downloading"}`),
		Entry("BackendInstallProgressEvent, zero value", workerctl.BackendInstallProgressEvent{},
			`{"op_id":"","node_id":"","backend":"","percentage":0}`),
	)

	// The file staging replies below must equal the single-key maps that the
	// worker's file staging handlers marshal today, so a worker that switches to
	// these structs sends the same bytes.
	DescribeTable("file staging payloads marshal to the pinned bytes",
		func(v any, expected string) {
			raw, err := json.Marshal(v)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(raw)).To(Equal(expected))
		},
		Entry("FileEnsureRequest", workerctl.FileEnsureRequest{Key: "k"}, `{"key":"k"}`),
		Entry("FileEnsureReply, success", workerctl.FileEnsureReply{LocalPath: "x"}, `{"local_path":"x"}`),
		Entry("FileEnsureReply, error", workerctl.FileEnsureReply{Error: "e"}, `{"error":"e"}`),

		Entry("FileStageRequest", workerctl.FileStageRequest{LocalPath: "p", Key: "k"}, `{"local_path":"p","key":"k"}`),
		Entry("FileStageReply, success", workerctl.FileStageReply{Key: "x"}, `{"key":"x"}`),
		Entry("FileStageReply, error", workerctl.FileStageReply{Error: "e"}, `{"error":"e"}`),

		Entry("FileTempRequest", workerctl.FileTempRequest{}, `{}`),
		Entry("FileTempReply, success", workerctl.FileTempReply{LocalPath: "x"}, `{"local_path":"x"}`),
		Entry("FileTempReply, error", workerctl.FileTempReply{Error: "e"}, `{"error":"e"}`),

		Entry("FileListDirRequest", workerctl.FileListDirRequest{KeyPrefix: "p/"}, `{"key_prefix":"p/"}`),
		Entry("FileListDirReply, success", workerctl.FileListDirReply{Files: []string{"a"}}, `{"files":["a"]}`),
		Entry("FileListDirReply, error", workerctl.FileListDirReply{Error: "e"}, `{"error":"e"}`),

		Entry("FileReleaseRequest, exact key", workerctl.FileReleaseRequest{Key: "k"}, `{"key":"k"}`),
		Entry("FileReleaseRequest, request id", workerctl.FileReleaseRequest{RequestID: "r"}, `{"request_id":"r"}`),
		Entry("FileReleaseReply, success", workerctl.FileReleaseReply{}, `{}`),
		Entry("FileReleaseReply, error", workerctl.FileReleaseReply{Error: "e"}, `{"error":"e"}`),
	)
})

var _ = Describe("Agent worker verbs", func() {
	It("names two verbs that the backend worker does not serve", func() {
		for _, v := range []string{workerctl.VerbMCPToolExecute, workerctl.VerbMCPDiscovery} {
			Expect(workerctl.AllVerbs()).ToNot(ContainElement(v), v)
		}
	})

	It("maps each verb onto its own path below the prefix", func() {
		Expect(workerctl.PathOf(workerctl.VerbMCPToolExecute)).To(Equal("/v1/control/mcp/tools/execute"))
		Expect(workerctl.PathOf(workerctl.VerbMCPDiscovery)).To(Equal("/v1/control/mcp/discovery"))
	})

	It("writes a progress line with no subject", func() {
		raw, err := json.Marshal(workerctl.Envelope{Progress: json.RawMessage(`{"a":1}`)})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).To(Equal(`{"progress":{"a":1}}`))
	})
})
