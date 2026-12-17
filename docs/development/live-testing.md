# Live testing

Unit tests cover the cases you thought of. Reviewers find the rest by running
the CLI on a real setup. Do that before you ask for review.

## Build and isolate

- Build with `task build` and run `./dist/dr`.
- Give every try a fresh config: `export HOME=$(mktemp -d)`, or
  `DATAROBOT_CLI_CONFIG=$(mktemp -d)/drconfig.yaml`. Never use your own
  `drconfig.yaml` or real credentials.
- After each command that writes the config, read the file on disk.

## Targets

- **Local grid.** Run [grids](https://github.com/datarobot/grids) with
  `make dev-up OVERLAY=authn-local`. Its README lists the URL
  (`https://grid.localtest.me`), the Keycloak test users and the OAuth clients.
  `make setup` there trusts the local certificate; without it, pass
  `--skip-certificate-check`.
  - API key with no browser: any `griddev_<uuid>` key signs in as a user of a
    new tenant (the README's "dev-identity" section).
  - OAuth: `dr auth login https://grid.localtest.me --oauth`. It opens your
    default browser. If the browser is still signed in to the grid's Keycloak,
    sign-in ends without a prompt. Use `--no-browser` to get the link instead.
- **Local Hub.** `make dev-up TOPOLOGY=hub-enclave` in grids serves the Hub at
  `https://hub.localtest.me`.
- **Staging.** Only with approval and a dedicated account: `task smoke-test` and
  the acceptance suites in [AGENTS.md](../../AGENTS.md#testing).

## What to try

Run the change in each case that applies.

| Case               | Try                                                                                                                                                                                                         |
| ------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Defaults           | The command with no flags at all.                                                                                                                                                                           |
| Overrides          | Each flag, its `DATAROBOT_CLI_*` env var, `--config` / `DATAROBOT_CLI_CONFIG`, `--profile`.                                                                                                                 |
| Config shapes      | Every shape [configuration.md](../user-guide/configuration.md#named-profiles) allows: root only, a profile with its own endpoint and token, a profile with only `ca-cert` that uses the root's credentials. |
| Second run         | Run again after a write. The saved file must work and keep its shape.                                                                                                                                       |
| Expiry and refusal | Expired token (`oauth-expiry` in the past), refused refresh, unknown OAuth client, wrong URL.                                                                                                               |
| Parallel runs      | Three at once, for anything that writes the config.                                                                                                                                                         |
| Non-interactive    | stdin from `/dev/null`, `--yes`, `--output-format json` (stdout stays valid JSON).                                                                                                                          |
| Existing users     | Start from a config the last release wrote. Nothing they didn't touch changes.                                                                                                                              |

## Terminal QA

The [`/qa` skill](../../.factory/skills/qa/SKILL.md) drives the CLI in a
terminal and picks flows from the diff. Its local target makes no API calls;
this page covers the API side.
