# gitness-cli

`gitness`, the command line of gitness, with an MCP server and an AI agent. Installation and commands: [Command line](../gitness-doc/docs/cli.md).

`scion` is a copy of `gitness-api/internal/scion`: change both. `workcopy` is the working copy of `gitness scion`.

## Test

From the root of the repository: `ci/cli/validate.sh` does the lint, the tests and gosec, `ci/cli/test-release.sh` builds the archives in `dist`, and `ci/cli/release.sh` publishes them in the release of a tag, on the server `RELEASE_URL`.
