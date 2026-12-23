# gitness-runner

A light CI runner in Go, which speaks the GitLab runner protocol. Installation, executors and variables: [Runners](../gitness-doc/docs/runners.md).

## Test it

```shell
go test ./...
docker build --target runner -t gitness-runner:latest .
GITNESS_RUNNER_TEST_DOCKER=docker go test ./internal/runner       # or another executor, with its variables
```

`GITNESS_RUNNER_TEST_HOST` is this machine as the jobs reach it (`host.docker.internal`). `virtualbox` and `parallels` take the programs of `internal/runner/testdata/fake`, with an image that has an SSH server in `FAKE_IMAGE`.

From the root of the repository, `ci/runner/validate.sh` does the lint, the tests and gosec, `ci/runner/test-release.sh` builds the binaries and the packages in `dist`, and `ci/runner/release.sh` publishes them in the release of a tag, on the server `RELEASE_URL`.
