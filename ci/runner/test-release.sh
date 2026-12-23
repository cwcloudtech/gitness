#!/usr/bin/env bash

#? Builds everything that a release has, without publishing it

set -e

source ./ci/runner/compute-env.sh
[[ -z "${CI}" ]] || trap clean_dist EXIT

goreleaser check
goreleaser release --snapshot --clean

echo "📦 Generated artifacts:"
ls -la "${SOURCE_DIR}/dist"
