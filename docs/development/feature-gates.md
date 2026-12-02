# Feature Flags

Feature flags allow commands to be hidden from users until they're ready for release. This is useful for developing new features behind a feature gate and only enabling them when they're ready.

## Purpose

Feature flags in this CLI serve to:

- Hide unreleased or experimental commands from end users
- Allow development teams to work on new features without exposing them in help text
- Provide a clean migration path for commands (keep them hidden until GA, then remove the flag)

**Security Note:** Feature flags are **not** an access control mechanism. Any user with shell access can enable a disabled feature via environment variable. They exist to prevent casual discovery of unfinished features.

## How It Works

Commands can declare a feature gate using Cobra's built-in `Annotations` map. During CLI initialization, any command with a disabled feature annotation is removed from the command tree.

```go
Annotations: map[string]string{
    features.AnnotationKey: features.GateMyFeature,
}
```

When a command is removed, it:
- Does not appear in `dr --help`
- Returns "unknown command" error if invoked directly
- Is implicitly unavailable for subcommands if its parent is removed

## The Gate Registry

Gate names live in a central registry in [`internal/features/registry.go`](../../internal/features/registry.go). The registry is the single source of truth for gate names and their lifecycle:

- **`Gate` records** describe active gates: name, stage, the version the gate shipped in, a one-line description, and an optional docs link.
- **`Tombstone` records** describe graduated gates: the name and the first release that shipped without it. Tombstones exist so the CLI can diagnose stale `DATAROBOT_CLI_FEATURE_*` environment variables instead of silently ignoring them.
- **Canonical name constants** (`features.GateEnclave`, `features.GatePipeline`, …) are what call sites pass to `features.SetGate`. A typo fails the registry-walk test (`cmd/feature_gates_test.go`) instead of silently hiding a command forever.

The registry-walk test builds the full command tree with every gate enabled, registered or not, and asserts that every `feature-gate` annotation names a registered gate. Enabling unregistered gates matters: `cli.CommandAdder` drops a command whose gate is off, so a typo'd gate would otherwise be filtered out before the walk could see it.

### Active gates

| Gate constant                 | Env var                                 | Gates         |
| ----------------------------- | --------------------------------------- | ------------- |
| `features.GateEnclave`        | `DATAROBOT_CLI_FEATURE_ENCLAVE`         | `dr enclave`  |
| `features.GatePipeline`       | `DATAROBOT_CLI_FEATURE_PIPELINE`        | `dr pipeline` |
| `features.GatePlatformInfo`   | `DATAROBOT_CLI_FEATURE_PLATFORM_INFO`   | `dr info`     |
| `features.GatePlatformDoctor` | `DATAROBOT_CLI_FEATURE_PLATFORM_DOCTOR` | `dr doctor`   |

### Graduated gates (tombstones)

| Gate             | Graduated in | Used to gate                         |
| ---------------- | ------------ | ------------------------------------ |
| `workload`       | v0.9.0       | `dr workload`, `dr artifact`         |
| `workload-alpha` | v0.13.1      | `workload config`, `up`, `promote`   |
| `build-studio`   | v0.19.0      | `dr build-studio`                    |
| `private-ca`     | v0.2.76      | private-CA TLS flags (runtime check) |

Tombstones are lifecycle records, not permanent name reservations. If a gate is reintroduced (as `pipeline`'s was, after its first GA), the tombstone is replaced by a registry entry.

## Gate Lifecycle

```text
SetGate(cmd, name) ──▶ ALPHA (registered, hidden, opt-in)
                              │ drop annotation + add tombstone
                              ▼
                              GA (normal command) + TOMBSTONE (name, graduated version)
                              │ gate reintroduced
                              ▼
                              back to ALPHA (tombstone replaced)
```

## Enabling a Feature

### Environment Variable (Primary Method)

Set the env var `DATAROBOT_CLI_FEATURE_<FEATURE_NAME>=true` or `=1`:

```bash
DATAROBOT_CLI_FEATURE_ENCLAVE=true dr enclave --help
```

Feature names are converted from lowercase with hyphens to uppercase with underscores (`features.EnvVarName` defines the rule):
- `platform-info` → `DATAROBOT_CLI_FEATURE_PLATFORM_INFO`
- `my-feature` → `DATAROBOT_CLI_FEATURE_MY_FEATURE`

### Config File (Future)

Config file support (e.g., a `features:` map in `drconfig.yaml`) is not yet implemented. See the TODO in `internal/features/features.go`. Currently, only environment variables work because feature gating happens during command registration (`init()`), before Viper configuration is loaded.

## Adding a Feature-Gated Command

1. **Register the gate** in `internal/features/registry.go`: add a canonical name constant and a `Gate` entry (name, stage, `Since`, description).

2. **Create the command package** (e.g., `cmd/mycommand/cmd.go`):

```go
package mycommand

import (
    "github.com/datarobot/cli/internal/features"
    "github.com/spf13/cobra"
)

func Cmd() *cobra.Command {
    return &cobra.Command{
        Use:     "mycommand",
        GroupID: "core",
        Short:   "My command",
        Annotations: map[string]string{
            features.AnnotationKey: features.GateMyCommand,
        },
    }
}
```

3. **Register in `cmd/root.go`** alongside other commands:

```go
RootCmd.AddCommand(
    // ... existing commands ...
    mycommand.Cmd(),
    // ...
)
```

That's it. `RootCmd` is a `cli.CommandAdder`, so `AddCommand` automatically filters any gated command whose feature is disabled.

## Gating Subcommands

To gate a subcommand, the **parent** command must also use `cli.CommandAdder` so that filtering applies when its children are registered:

```go
func Cmd() *cobra.Command {
    parent := &cobra.Command{Use: "parent"}

    adder := &cli.CommandAdder{Command: parent}
    adder.AddCommand(
        ungatedSubCmd,
        gatedSubCmd, // filtered at registration time if feature is off
    )

    return parent
}
```

When the parent command itself is gated and disabled, child commands are implicitly unavailable because the parent is never added to the tree.

`cmd/workload/cmd.go` is set up this way: `dr workload` is not gated, and it registers its subcommands through a `cli.CommandAdder`, so a new alpha subcommand only needs `features.SetGate(c, features.GateWorkloadAlpha)` (registered first) to stay behind `DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA=true`. No workload subcommand is gated today.

## Invocation Hints

A filtered command stays out of help and completion, but invoking it directly explains why it is missing instead of printing the root usage block:

```text
$ dr enclave list
Error: unknown command: enclave

"enclave" is behind a feature gate. To enable it:
  export DATAROBOT_CLI_FEATURE_ENCLAVE=true
```

How it works:

- When `cli.CommandAdder.AddCommand` filters a command, it calls `features.RecordFiltered`, which stores an annotation on the **parent** for the child's name and every alias. The record lives on the tree, not in a package-level map, so trees built with different gate states (parallel tests) never share it.
- The parent's `Args` validator (`rejectUnknownCommand` in `cmd/root_helpers.go`, used by the root command and installed on every pure parent by `setUnknownArgGuards`) looks the first token up with `features.FilteredGate`. A match returns a `*features.GatedCommandError` and silences usage; anything else gets the plain `unknown command: <token>` error, unchanged.
- Cobra parses flags before `Args` runs, so `dr enclave list --foo` would fail on the flag first. The root's `FlagErrorFunc` (`gateHintOnFlagError`, inherited by every command) returns the same hint when the first positional token names a filtered command, and passes every other flag error through untouched.
- The hint is part of the error, so it goes to stderr, and under `--output-format json` it is carried inside the JSON error object. Stdout stays empty.
- Nested gates work the same way: a gated subcommand registered through a nested `cli.CommandAdder` gets a hint naming its path, for example `"workload foo"`.

The hint only fires where the guard is in place. A parent command with its own `Run`, `RunE`, or explicit `Args` keeps its own validation, so a gated child under such a parent still reports whatever that validator returns.

## Removing a Feature Gate (GA Release)

When a feature is ready for general availability:

1. Delete the `Annotations` map from the command
2. **Add a `Tombstone` to the registry** (`internal/features/registry.go`) recording the gate name and the first release that ships without it — this is what makes stale env vars diagnosable instead of silently ignored
3. Remove the gate's `Gate` entry and constant (a name cannot be both a gate and a tombstone)
4. Invert the command's gate tests so they assert it is present by default, move its telemetry paths into `expectedTrackedCommands` in `cmd/telemetry_wiring_test.go`, and drop the gate note from its docs page. The feature is then permanently available.

```go
// Before (gated)
&cobra.Command{
    Use:     "mycommand",
    Annotations: map[string]string{
        features.AnnotationKey: features.GateMyCommand,
    },
}

// After (GA)
&cobra.Command{
    Use:     "mycommand",
    // No annotations
}
```

## Testing

Feature flags are tested via:

- Unit tests in `internal/features/registry_test.go` pinning the registry and tombstone seeds
- Unit tests in `internal/features/features_test.go` covering `Enabled()`
- Unit tests in `internal/cli/command_test.go` covering `CommandAdder`
- The registry-walk test in `cmd/feature_gates_test.go`, which fails on any annotation naming an unregistered gate
- Integration tests in `cmd/root_test.go` verifying runtime behavior
- Manual testing with env vars: `DATAROBOT_CLI_FEATURE_<NAME>=true dr <command>`

## Limitations

- **Config file support not yet implemented** — only env vars work (TODO in code)
- Feature flags are evaluated at CLI startup, not at runtime
- Enabling a feature via env var affects the entire CLI session
- Disabling a feature is not supported (only enabled or absent)
- Stale env vars for graduated gates are not yet warned about (planned; the tombstone data is already in place)
