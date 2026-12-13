package sandbox

import "errors"

// Errors returned by backends and sandboxes. Test them with errors.Is.
var (
	// ErrUnsupported means the host cannot run this backend: no /dev/kvm, a
	// missing binary, or a version below the minimum. The message names the
	// missing piece.
	ErrUnsupported = errors.New("sandbox: unsupported on this host")
	// ErrGone means the guest stopped: a crash, an exit, a suspend or
	// Destroy. Checkpoint still works after ErrGone while the upper layer
	// exists.
	ErrGone = errors.New("sandbox: guest is gone")
	// ErrBusy means a checkpoint, refresh or suspend is already running on
	// this sandbox.
	ErrBusy = errors.New("sandbox: busy")
)

// ErrNoActor means a store call needed a user to act for and none was
// served: the call came from a background task, such as the suspend of an
// idle sandbox, not from a request. Nothing was changed. A caller that can
// wait for the next request treats it as "not now"; the changes stay in the
// sandbox.
var ErrNoActor = errors.New("no request is being served, so there is no user to act for")

// ErrCallEnded means the host refused a store call because the request that
// it was made for had ended. A sandbox that was still being made when its
// call returned can meet it: the next call makes the sandbox again.
var ErrCallEnded = errors.New("the request this was made for has ended")
