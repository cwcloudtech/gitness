#!/usr/bin/env bash

export SOURCE_DIR="gitness-runner"
export GORELEASER_IMAGE="${GORELEASER_IMAGE:-goreleaser/goreleaser:v2.20.7}"

#? Where the release is published: a GitLab, or later a gitness, which has the same API
export RELEASE_URL="${RELEASE_URL:-${CI_SERVER_URL:-https://gitlab.cwcloud.tech}}"
export RELEASE_OWNER="${RELEASE_OWNER:-${CI_PROJECT_NAMESPACE:-oss}}"
export RELEASE_PROJECT="${RELEASE_PROJECT:-${CI_PROJECT_NAME:-gitness}}"

goreleaser() {
  docker run --rm \
    -v "${PWD}:/src" \
    -w "/src/${SOURCE_DIR}" \
    -e GOFLAGS=-buildvcs=false \
    -e GITLAB_TOKEN \
    -e RELEASE_URL \
    -e RELEASE_OWNER \
    -e RELEASE_PROJECT \
    "${GORELEASER_IMAGE}" "$@"
}

#? In a pipeline, the files of root left in dist would stop the next git clean of the runner
clean_dist() {
  docker run --rm -v "${PWD}/${SOURCE_DIR}:/src" --entrypoint rm "${GORELEASER_IMAGE}" -rf /src/dist
}
