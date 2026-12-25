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

| Gate constant                 | Env var                                 | Gates                    |
| ----------------------------- | --------------------------------------- | ------------------------ |
| `features.GateEnclave`        | `DATAROBOT_CLI_FEATURE_ENCLAVE`         | `dr enclave`             |
| `features.GateOAuthLogin`     | `DATAROBOT_CLI_FEATURE_OAUTH_LOGIN`     | `dr auth login --oauth`  |
| `features.GatePipeline`       | `DATAROBOT_CLI_FEATURE_PIPELINE`        | `dr pipeline`            |
| `features.GatePlatformDoctor` | `DATAROBOT_CLI_FEATURE_PLATFORM_DOCTOR` | `dr doctor`              |
| `features.GateWorkloadAlpha`  | `DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA`  | `dr workload token-pool` |

### Graduated gates (tombstones)

| Gate            | Graduated in | Used to gate                         |
| --------------- | ------------ | ------------------------------------ |
| `workload`      | v0.9.0       | `dr workload`, `dr artifact`         |
| `build-studio`  | v0.19.0      | `dr build-studio`                    |
| `private-ca`    | v0.2.76      | private-CA TLS flags (runtime check) |
| `platform-info` | v0.28.0      | `dr info`                            |

Tombstones are lifecycle records, not permanent name reservations. If a gate is reintroduced (as `pipeline`'s and `workload-alpha`'s were, after their first GA), the tombstone is replaced by a registry entry.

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

## Listing Gates (`dr self features`)

`dr self features` prints the registry as users see it: one row per active gate (name, stage, `Since`, enabled or disabled in the current environment, the env var that enables it, and the description), then a "Graduated (no longer needed)" table built from the tombstones. With `--output-format json`, stdout is a single object with `gates` and `graduated` arrays.

The command reads `AllGates`, `AllTombstones`, `Enabled`, and `EnvVarName`, so a new `Gate` or `Tombstone` entry shows up with no extra wiring. Fill in `Description` with something a user can act on, since this is where they read it. A `DocsURL` adds a DOCS column to the table.

## Enabling a Feature

### Environment Variable (Primary Method)

Set the env var `DATAROBOT_CLI_FEATURE_<FEATURE_NAME>=true` or `=1`:

```bash
DATAROBOT_CLI_FEATURE_ENCLAVE=true dr enclave --help
```

Feature names are converted from lowercase with hyphens to uppercase with underscores (`features.EnvVarName` defines the rule):
- `platform-doctor` → `DATAROBOT_CLI_FEATURE_PLATFORM_DOCTOR`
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

## Gating a Flag

A gate can also cover a flag or setting of a command that stays visible. The command annotation cannot do that, so check the gate at run time with `features.Enabled`. `oauth-login` is the example: it gates `--oauth`, `--oauth-client-id` and `DATAROBOT_CLI_OAUTH` on `dr auth login`.

- **Hide the flag, keep it registered.** Call `MarkHidden` when `features.Enabled(gate)` is false, while building the command. Cobra then does not list it, and using it reaches your hint instead of a bare "unknown flag". The gate is read once at tree-build time, so set the env var before `Cmd()` runs in tests.
- **Refuse, don't ignore.** Return a `*features.GatedFeatureError{Feature, Gate}` when the user asks for the gated behavior. Its message names the env var that enables it. Ignoring the flag would run the ungated behavior instead of the one asked for.
- **Cover every way in.** A flag often has an env var or a second caller. For `--oauth`, `auth.EnsureAuthenticated` also reads `DATAROBOT_CLI_OAUTH`, so it checks the gate too. With the gate off it warns and ignores the variable, because no flag was typed to refuse.
- **Leave state alone.** The gate covers the opt-in, not what it already stored: an OAuth session saved before the gate keeps refreshing.
- **Keep the help in step.** Drop the flag's paragraph from `Long` while the gate is off.
- **Do not confuse the two variables.** `DATAROBOT_CLI_OAUTH` asks for the OAuth sign-in; `DATAROBOT_CLI_FEATURE_OAUTH_LOGIN` only makes it available.

## Invocation Hints

A filtered command stays out of help and completion, but invoking it directly explains why it is missing instead of printing the root usage block:

```text
$ dr enclave list
Error: unknown command: enclave

"enclave" is behind a feature gate. To enable it:
  export DATAROBOT_CLI_FEATURE_ENCLAVE=true
```

The hint only fires where the `handleUnknownCommand` guard (`cmd/root_helpers.go`) is in place: the root command and every pure parent that `setUnknownArgGuards` reaches. A parent command with its own `Run`, `RunE`, or explicit `Args` keeps its own validation, so a gated child under such a parent still reports whatever that validator returns.

## Removing a Feature Gate (GA Release)

When a feature is ready for general availability:

1. Delete the `Annotations` map from the command
2. **Add a `Tombstone` to the registry** (`internal/features/registry.go`) recording the gate name and the first release that ships without it — this is what makes stale env vars diagnosable instead of silently ignored
3. Remove the gate's `Gate` entry and constant (a name cannot be both a gate and a tombstone)
4. Invert the command's gate tests so they assert it is present by default, move its telemetry paths into `expectedTrackedCommands` in `cmd/telemetry_wiring_test.go`, and drop the gate note from its docs page. Run `grep -rn "feature-gated" docs` too: the command index (`docs/commands/README.md`) labels gated commands in its table and tree. The feature is then permanently available.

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
- Unit tests for a gated flag, such as `TestOAuthClientID_GateOff` and `TestCmd_OAuthFlagsFollowGate` in `cmd/auth/login/cmd_test.go`
- The registry-walk test in `cmd/feature_gates_test.go`, which fails on any annotation naming an unregistered gate
- Integration tests in `cmd/root_test.go` verifying runtime behavior
- Manual testing with env vars: `DATAROBOT_CLI_FEATURE_<NAME>=true dr <command>`

## Limitations

- **Config file support not yet implemented** — only env vars work (TODO in code)
- Feature flags are evaluated at CLI startup, not at runtime
- Enabling a feature via env var affects the entire CLI session
- Disabling a feature is not supported (only enabled or absent)
- Stale env vars for graduated gates are not yet warned about (planned; the tombstone data is already in place)
