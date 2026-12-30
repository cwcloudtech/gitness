# gitness-cli

`gitness`, the command line of gitness, with an MCP server and an AI agent. Installation and commands: [Command line](../gitness-doc/docs/cli.md).

`gitness tui` is the interface in the terminal: its views are in `cmd/tui.go`, and the other commands come from the tree of Cobra, so a new one is in it at once. It's asked twice unless its last word is in `reads` (`tui/command.go`). `tui` is the same package as in the CLI of CWCloud: change both. go-tui doesn't compile for the browser: `web-mod.sh` makes a copy of it with `_go-tui/browser.go`, and `web.sh` builds with this copy. `tui/machine.go` is for a terminal, `tui/browser.go` for the page (`gitness-ui/src/ide/shell/cli.worker.ts`).

`scion` is a copy of `gitness-api/internal/scion`: change both. `workcopy` is the working copy of `gitness scion`.

## Test

From the root of the repository: `ci/cli/validate.sh` does the lint, the tests and gosec, `ci/cli/test-release.sh` builds the archives in `dist`, and `ci/cli/release.sh` publishes them in the release of a tag, on the server `RELEASE_URL`.
