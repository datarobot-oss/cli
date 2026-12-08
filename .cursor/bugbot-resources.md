# Lock & Resource Lifecycle

## Lock Acquisition Must Be Traced

Locks must be acquired and released with clear, traceable paths — always use `defer lock.Unlock()`.

## Lock Error Handling

Lock acquisition and release errors must never be silently ignored.

## Timeouts on Long-Running Locks

Phases that hold locks for extended periods must have context timeouts.

## Requests on the Command's Critical Path Must Carry the Command Context

A request made from `RunE`, a pre-run hook, or a poll loop the command gates
must be built with the command's context (`cmd.Context()` via
`http.NewRequestWithContext`), never `context.Background()` — a
context-less request cannot be cancelled by Ctrl-C, so an unreachable
endpoint makes the command wait out its full request timeout instead of
exiting (issue #1147: `dr auth check` ignored SIGINT for ~60s). The verb
helpers in `internal/drapi` build context-less requests by design; on a
critical path, build the request yourself, authorize with
`drapi.AuthorizeRequest` (which resolves the token on `req.Context()`), and
send with `drapi.Do`. See docs/development/drapi-client.md, "Context and
cancellation".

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
