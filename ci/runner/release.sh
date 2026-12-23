#!/usr/bin/env bash

#? Publishes the assets of the tag in its release. The other program of the repository adds its own to the same release.

set -e

source ./ci/runner/compute-env.sh
[[ -z "${CI}" ]] || trap clean_dist EXIT

if [[ -z "${CI_COMMIT_TAG}" ]]; then
  echo "❌ This isn't the pipeline of a tag"
  exit 1
fi

#? API token: the token part of GIT_CWCLOUD_CREDENTIALS ({username}:{token})
export GITLAB_TOKEN="${GITLAB_TOKEN:-${GIT_CWCLOUD_CREDENTIALS#*:}}"
if [[ -z "${GITLAB_TOKEN}" ]]; then
  echo "❌ GIT_CWCLOUD_CREDENTIALS is not set"
  exit 1
fi

goreleaser release --clean
echo "✅ ${SOURCE_DIR} ${CI_COMMIT_TAG} is released on ${RELEASE_URL}"
