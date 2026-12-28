#!/usr/bin/env bash

export APP_PREFIX="gitness"
export VERSION="$(grep -oE "^[0-9\.]+$" VERSION)"
export VERSION_SHA="${VERSION}-${CI_COMMIT_SHORT_SHA:-local}"
export REVISION="${CI_COMMIT_SHA:-$(git rev-parse HEAD)}"
export CI_REGISTRY="${CI_REGISTRY:-local}"
export CI_REGISTRY_USER="${CI_REGISTRY_USERNAME:-${CI_REGISTRY_USER:-gitlab-ci-token}}"
export CI_SCAN_EXIT_CODE="${CI_SCAN_EXIT_CODE:-0}"
export CI_SCAN_SEVERITY="${CI_SCAN_SEVERITY:-CRITICAL}"

echo "VERSION=${VERSION}" > .env.ci
echo "VERSION_SHA=${VERSION_SHA}" >> .env.ci

#? What each image is made of. VERSION is written in all of them: a new version builds them again
sources_of() {
  case "${1}" in
    api) echo "gitness-api gitness-db/migrations Dockerfile VERSION" ;;
    ui) echo "gitness-ui gitness-cli .docker Dockerfile VERSION" ;;
    runner) echo "gitness-runner VERSION" ;;
    doc) echo "gitness-doc VERSION" ;;
    *) echo "❌ Unknown image: ${1}" >&2; return 1 ;;
  esac
}

registry_login() {
  echo "${CI_REGISTRY_PASSWORD}" | docker login "${CI_REGISTRY}" --username "${CI_REGISTRY_USER}" --password-stdin
}
