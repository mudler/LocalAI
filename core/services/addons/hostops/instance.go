// SPDX-License-Identifier: MIT
package hostops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/pkg/sanitize"
	"github.com/mudler/xlog"
)

// ErrUnavailable is what a host interface answers when the feature does not
// run on this server, for example P2P while it is off. The broker answers it
// with HTTP 503 and the code unavailable.
var ErrUnavailable = errors.New("not available on this server")

var errInstanceUnavailable = ErrUnavailable

// decodeArguments refuses unknown fields and trailing values. The decoder's
// own error can quote a value of the add-on, so it is dropped.
func decodeArguments(raw json.RawMessage, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil || d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("%w: arguments", ErrBadRequest)
	}
	return nil
}

// instanceOps are the operations over the instance itself, apart from the
// credentials. Like those, they are answered to the candidate of an upgrade.
var instanceOps = []string{OpSystemInfo, OpModelsRecommend, OpModelsInstall, OpModelsStatus,
	OpBackendsList, OpBackendsInstall, OpBackendsUpgrade, OpBackendsStatus,
	OpUpdateSettingsGet, OpUpdateSettingsSet, OpBrandingSet, OpBrandingClear,
	OpSetupComplete, OpSetupReopen, OpUsersLimitSet, OpUsersLimitClear, OpUsersLimitStatus,
	OpP2PRelaysSet, OpP2PRelayCredentialSet, OpP2PRelayCredentialDelete, OpP2PStatus}

// answersCandidate reports whether op is answered to the process of an upgrade
// that has not committed, as it will be after. Without it that process would
// be told "never" where the truth is "not yet". Its handlers change nothing.
func answersCandidate(op string) bool {
	return strings.HasPrefix(op, "credentials.") || slices.Contains(instanceOps, op)
}

// Refuse is a refusal of the host whose message the add-on is told. The
// message is fixed text of the host: it never holds a path or a value.
func Refuse(message string) error { return &refusal{message} }

type refusal struct{ message string }

// ErrOutcomeUnknown marks a refusal of a call that may have run all the same.
var ErrOutcomeUnknown = errors.New("the outcome is unknown")

// UnknownOutcome is Refusal for a call that was handed on and got no answer.
func UnknownOutcome(message string) error {
	return fmt.Errorf("%w (%w)", &refusal{message}, ErrOutcomeUnknown)
}

func (r *refusal) Error() string { return r.message }
func (r *refusal) Unwrap() error { return ErrConflict }

// InstanceAudit records a change of the instance twice: before it is made,
// with outcome "requested", and after, with "done", "refused" or "failed".
// It gets no actor and no secret. For an install, done means the job is
// queued.
type InstanceAudit func(op, addonID, target, operationID, outcome string) error

// change records the request, makes the change and records how it ended.
func change(audit InstanceAudit, op string, call Call, target string, apply func() error) error {
	record := func(outcome string) error {
		if audit == nil {
			return nil
		}
		return audit(op, call.AddonID, target, call.OperationID, outcome)
	}
	if err := record("requested"); err != nil {
		// Nothing changes that cannot be recorded.
		xlog.Warn("Could not audit a change an add-on asked for; it is refused", "addon", call.AddonID, "op", op, "error", err)
		return errors.New("audit unavailable")
	}
	err := apply()
	outcome := "done"
	switch {
	case errors.Is(err, ErrConflict), errors.Is(err, ErrNotFound), errors.Is(err, ErrBadRequest), errors.Is(err, errNotAllowed):
		outcome = "refused"
	case err != nil:
		outcome = "failed"
		xlog.Warn("A change an add-on asked for failed", "addon", call.AddonID, "op", op, "error", err)
	}
	if auditErr := record(outcome); auditErr != nil {
		xlog.Warn("Could not audit how a change an add-on asked for ended", "addon", call.AddonID, "op", op, "outcome", outcome, "error", auditErr)
	}
	return err
}

// galleryName is a name of a gallery entry, alone or as gallery@name. Names
// may hold ':' (a quantization or a variant), never a slash.
var galleryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+:-]*(@[A-Za-z0-9][A-Za-z0-9._+:-]*)?$`)

// uriSchemes start the references that the installers fetch by address. A
// name that starts like one is refused, also though no gallery has it.
var uriSchemes = []string{"data", "dir", "file", "ftp", "github", "hf", "http", "https", "huggingface", "oci", "ocifile", "ollama", "s3", "modelscope"}

// checkGalleryName refuses anything but a plain name: what an add-on may
// install is what the galleries of the deployment list.
func checkGalleryName(name string) error {
	bad := len(name) > 200 || !galleryName.MatchString(name)
	for part := range strings.SplitSeq(name, "@") {
		scheme, _, found := strings.Cut(part, ":")
		bad = bad || found && slices.Contains(uriSchemes, strings.ToLower(scheme))
	}
	if bad {
		return fmt.Errorf("%w: name", ErrBadRequest)
	}
	return nil
}

// The states of an install job.
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobDone      = "done"
	JobFailed    = "failed"
	JobCancelled = "cancelled"
)

// JobStatus is how far an install job is. Error is cleaned before an add-on
// sees it (safeJobError).
type JobStatus struct {
	State    string  `json:"state"`
	Progress float64 `json:"progress"`
	Error    string  `json:"error,omitempty"`
}

func (s JobStatus) finished() bool { return s.State != JobQueued && s.State != JobRunning }

// JobReader reads an install job; false when the host no longer knows it.
type JobReader interface {
	JobStatus(jobID string) (JobStatus, bool)
}

var (
	// addressLike is a word that can name a place: anything with a slash or a
	// backslash (a path or a URL), or an IP address with or without a port.
	addressLike = regexp.MustCompile(`\S*[/\\]\S*|\S*\b(?:\d{1,3}\.){3}\d{1,3}\b\S*|\S*(?:[0-9a-fA-F]{0,4}:){2,}[0-9a-fA-F]{0,4}\S*`)
	// lookupName is the host name of a failed resolution.
	lookupName = regexp.MustCompile(`\b(lookup) \S+`)
)

// safeJobError drops from the text of a failure what names a place of the
// server or of its network, and what looks like a secret.
func safeJobError(s string) string {
	s = sanitize.Text(s, 0)
	s = lookupName.ReplaceAllString(s, "$1 [removed]")
	return sanitize.Cap(addressLike.ReplaceAllString(s, "[removed]"), 300)
}

const (
	// instanceJobsRunning bounds the unfinished installs of one add-on: the
	// calls return at once, so the bound on running calls does not hold them.
	instanceJobsRunning = 4
	// instanceJobsKept bounds the jobs of one add-on that stay readable.
	instanceJobsKept = 32
)

// instanceJob is a job an add-on started. id is "" while it is being started.
type instanceJob struct{ id, kind, op, name string }

// InstanceJobs remembers the installs each add-on started, so that it can read
// those and no other. It lives as long as the process, as the jobs do.
type InstanceJobs struct {
	mu   sync.Mutex
	byID map[string][]*instanceJob
}

// NewInstanceJobs is one memory for the model and the backend operations,
// which share the bound.
func NewInstanceJobs() *InstanceJobs { return &InstanceJobs{byID: map[string][]*instanceJob{}} }

// start runs begin unless the add-on already has an unfinished job of the same
// operation and name, whose ID is then answered.
func (j *InstanceJobs) start(addonID, kind, op, name string, host JobReader, begin func() (string, error)) (string, error) {
	j.mu.Lock()
	running := 0
	for _, job := range j.byID[addonID] {
		if job.id != "" {
			if s, ok := host.JobStatus(job.id); !ok || s.finished() {
				continue
			}
		}
		running++
		if job.op == op && job.name == name {
			j.mu.Unlock()
			if job.id == "" {
				return "", Refuse("this install is being started; retry")
			}
			return job.id, nil
		}
	}
	if running >= instanceJobsRunning {
		j.mu.Unlock()
		return "", Refuse("too many installs run")
	}
	job := &instanceJob{kind: kind, op: op, name: name}
	list := append(j.byID[addonID], job)
	if len(list) > instanceJobsKept {
		// The oldest goes. Unfinished ones are at most instanceJobsRunning,
		// all newer than the 28 that must have finished.
		list = slices.Delete(list, 0, 1)
	}
	j.byID[addonID] = list
	j.mu.Unlock()

	id, err := begin()
	j.mu.Lock()
	defer j.mu.Unlock()
	if err != nil {
		j.byID[addonID] = slices.DeleteFunc(j.byID[addonID], func(e *instanceJob) bool { return e == job })
		return "", err
	}
	job.id = id
	return id, nil
}

// owns reports whether the add-on started this job of this kind.
func (j *InstanceJobs) owns(addonID, kind, id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.ContainsFunc(j.byID[addonID], func(e *instanceJob) bool { return e.id == id && e.kind == kind })
}

// statusHandler answers the status operation of one kind of job.
func (j *InstanceJobs) statusHandler(kind string, host JobReader) Handler {
	return func(_ context.Context, call Call) (json.RawMessage, error) {
		var a struct {
			JobID string `json:"jobId"`
		}
		if err := decodeArguments(call.Arguments, &a); err != nil {
			return nil, err
		}
		if a.JobID == "" {
			return nil, fmt.Errorf("%w: jobId", ErrBadRequest)
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		if !j.owns(call.AddonID, kind, a.JobID) {
			return nil, ErrNotFound
		}
		s, ok := host.JobStatus(a.JobID)
		if !ok {
			return nil, ErrNotFound
		}
		s.Error = safeJobError(s.Error)
		return json.Marshal(s)
	}
}

// installHandler answers an operation that queues a job for one gallery name,
// given in the argument field.
func (j *InstanceJobs) installHandler(op, kind, field string, audit InstanceAudit, host JobReader, begin func(ctx context.Context, addonID, name string) (string, error)) Handler {
	return func(ctx context.Context, call Call) (json.RawMessage, error) {
		var a map[string]string
		if err := decodeArguments(call.Arguments, &a); err != nil {
			return nil, err
		}
		name, ok := a[field]
		if !ok || len(a) != 1 {
			return nil, fmt.Errorf("%w: arguments", ErrBadRequest)
		}
		if err := checkGalleryName(name); err != nil {
			return nil, err
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		var id string
		if err := change(audit, op, call, name, func() (err error) {
			id, err = j.start(call.AddonID, kind, op, name, host, func() (string, error) { return begin(ctx, call.AddonID, name) })
			return err
		}); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"jobId": id})
	}
}
