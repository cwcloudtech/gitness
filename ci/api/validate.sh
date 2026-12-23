#!/usr/bin/env bash

#? validate.sh [lint] [test] [gosec]: everything by default

set -e

[[ $# -gt 0 ]] || set -- lint test gosec

for check in "$@"; do
  echo "== gitness-api: ${check}"
  case "${check}" in
    lint) (cd gitness-api && docker compose -p gitness-api-lint -f docker-compose-linter.yml run --rm --build linter) ;;
    test) docker build --target api-tests -t gitness-api-tests . && docker run --rm gitness-api-tests ;;
    gosec) (cd gitness-api && docker compose -p gitness-api-gosec -f docker-compose-linter.yml run --rm --build gosec) ;;
    *) echo "❌ Unknown check: ${check}"; exit 1 ;;
  esac
done
