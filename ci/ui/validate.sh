#!/usr/bin/env bash

#? The interface builds, its types are right and are the ones of the API, and the translations are complete

set -e

docker build --target ui-build -t gitness-ui-build .
# The programs of the terminal of the Web IDE
docker build --target cli-build .
docker run --rm -v "${PWD}/gitness-ui/tools:/app/tools:ro" -v "${PWD}/gitness-api/internal/openapi/schemas.txt:/schemas.txt:ro" -e GITNESS_SCHEMAS=/schemas.txt gitness-ui-build \
  sh -c "pnpm run types --check && pnpm run check && pnpm run i18n"
