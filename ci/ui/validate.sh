#!/usr/bin/env bash

#? The translations are complete, and the interface builds

set -e

docker build --target ui-build -t gitness-ui-build .
docker run --rm -v "${PWD}/gitness-ui/tools:/app/tools:ro" gitness-ui-build pnpm run i18n
