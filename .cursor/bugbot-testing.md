# Testing & Verification

## Race Detector Must Pass

All concurrent code must pass tests with the `-race` flag.

## Error Path Coverage

Test unhappy paths (timeout, permissions, network errors, missing resources), not just the happy path.

## Test Seams and Mocking

Depend on interfaces, not concrete types, so dependencies can be mocked in tests.

## Platform-Specific Testing

Platform-specific implementations must be tested on target platforms.

## Pagination Testing

Test pagination for single page, multiple pages, edge cases, and host boundary validation.

## Output Format Testing

Output tests must verify actual formatting and structure, not just keyword presence.

## Test Isolation From Ambient State

Tests must not depend on the developer's shell or machine. Flag any test that reads or writes state it did not set up itself:

- Tests that read credentials, profiles, or the config directory must call `testutil.IsolateAmbientState(t, t.TempDir())` first. It clears the credential and profile env vars and points `HOME` and the XDG config at the temp dir.
- Credential or endpoint env vars a test needs must be set explicitly with `t.Setenv` in that test.
- The user's config (`drconfig.yaml`, profiles, the config directory) must never be the real home directory.
- The working directory must be changed with `t.Chdir` when the code under test resolves paths relative to it.
- A test that needs a credential sets it explicitly; it never inherits one.

A test that passes only when the developer's shell is empty, or fails when it is set, is a defect in the test, not a reason to document the variable in `AGENTS.md`.
