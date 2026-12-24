#!/usr/bin/env bash

#? Builds everything that a release has, without publishing it

set -e

source ./ci/cli/compute-env.sh
[[ -z "${CI}" ]] || trap clean_dist EXIT

goreleaser check || [[ $? -eq 2 ]] # 2: valid, with a deprecated part (the Homebrew formula)
goreleaser release --snapshot --clean

echo "📦 Generated artifacts:"
ls -la "${SOURCE_DIR}/dist"
