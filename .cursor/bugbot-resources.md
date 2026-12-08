# Lock & Resource Lifecycle

## Lock Acquisition Must Be Traced

Locks must be acquired and released with clear, traceable paths — always use `defer lock.Unlock()`.

## Lock Error Handling

Lock acquisition and release errors must never be silently ignored.

## Timeouts on Long-Running Locks

Phases that hold locks for extended periods must have context timeouts.

## Requests the User Waits On Must Carry the Command Context

Context follows the user's attention: any request the user can be waiting on
— a `RunE`, a pre-run hook, a poll/wait loop the command gates — must be
built with the command's context (`cmd.Context()` via
`http.NewRequestWithContext`), never `context.Background()`. Context-less is
for bounded background work only, where the client timeout is the backstop.

The failure mode is issue #1147: a context-less request cannot be cancelled
by Ctrl-C, so an unreachable endpoint made `dr auth check` wait out its full
~60s timeout instead of exiting. The verb helpers in `internal/drapi` build
context-less requests by design; where the user waits, build the request
yourself, authorize with `drapi.AuthorizeRequest` (which resolves the token
on `req.Context()`), and send with `drapi.Do`. See
docs/development/drapi-client.md, "Context and cancellation".

## Double-Release Safety

If a lock can be released multiple times, the operation must be idempotent or documented as non-idempotent.

## Disk Space Checks Before Writes

Validate available disk space before any writes.

## Rollback Idempotency

Rollback and restore operations must be idempotent.

## File Permissions & Attributes Preserved

File modes, symlinks, and extended attributes must be preserved through backup and restore cycles.

## Duplicated Constants Need a Canonical-Source Comment

When an import cycle forces a second copy of a shared constant (timeout, retry count), comment
it as a duplicate pointing at the canonical definition — so the two don't drift silently.
