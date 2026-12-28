// Package instancejoin lets one LocalAI instance join another one as a worker,
// through a share link, with no separate `local-ai worker` command.
//
// The instance that accepts workers (A, with a worker pool) makes a join token
// and writes it into a share link with its base URL and its instance ID. The
// instance that joins (B) redeems the link: it runs the worker of `local-ai
// worker` inside its own process (worker.Serve), which registers with A and
// holds a websocket tunnel to it. B keeps serving its own users. Only the
// compute of its backends is shared: its chats, agents, files and accounts stay
// on B.
//
// B keeps the join in its data path, without the token after the first
// registration, so it reconnects after a restart with the own credential that
// the worker got. Two checks keep the two instances out of a loop: B refuses a
// link to itself or to an instance that is a worker of B, and A refuses a
// worker that is itself or an instance that A has joined.
//
// The state is per instance: a join belongs to the process that runs it, and an
// instance in distributed mode cannot join (it has no single process to lend).
package instancejoin
