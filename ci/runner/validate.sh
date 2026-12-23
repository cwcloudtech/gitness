#!/usr/bin/env bash

#? validate.sh [lint] [test] [gosec]: everything by default

set -e

source ./ci/runner/compute-env.sh
cd "${SOURCE_DIR}"

[[ $# -gt 0 ]] || set -- lint test gosec

for check in "$@"; do
  echo "== ${SOURCE_DIR}: ${check}"
  case "${check}" in
    lint) docker compose -p "${SOURCE_DIR}-lint" -f docker-compose-linter.yml run --rm --build linter ;;
    test) docker compose -p "${SOURCE_DIR}-test" -f docker-compose-test.yml run --rm --build tests ;;
    gosec) docker compose -p "${SOURCE_DIR}-gosec" -f docker-compose-linter.yml run --rm --build gosec ;;
    *) echo "❌ Unknown check: ${check}"; exit 1 ;;
  esac
done
