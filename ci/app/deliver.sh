#!/usr/bin/env bash

#? deliver.sh {api|ui|runner|doc}: builds, pushes and scans an image, when what it's made of
#? has changed since the last one that was delivered (its revision is one of its labels).
#? A new version is a change: the image tells its own. Otherwise the last image keeps the tag of the version.
#? FORCE_DELIVER=true builds it anyway.

set -e

source ./ci/app/compute-env.sh

app="${1}"
sources="$(sources_of "${app}")"
image="${CI_REGISTRY}/${APP_PREFIX}-${app}"

registry_login

#? A first image isn't found: anything else that goes wrong only costs a build
delivered="$(docker buildx imagetools inspect "${image}:latest" --format '{{json .Image}}' 2>/dev/null | grep -oE '"org.opencontainers.image.revision": ?"[0-9a-f]{40}"' | grep -oE '[0-9a-f]{40}' | head -n1 || :)"

if [[ "${FORCE_DELIVER}" != "true" && -n "${delivered}" ]] && git cat-file -e "${delivered}^{commit}" 2>/dev/null; then
  # shellcheck disable=SC2086
  if git diff --quiet "${delivered}" HEAD -- ${sources}; then
    echo "⏭️  ${app}: nothing has changed since ${delivered:0:8}, the last image gets the tag ${VERSION}"
    docker buildx imagetools create --tag "${image}:${VERSION}" "${image}:latest"
    exit 0
  fi
fi

sha="$(git rev-parse --short HEAD)"
details="$(git log --pretty=format:"%an, %ar : %s" -1)"
#? jq isn't available in the CI: the backslashes, then the quotes of the message are escaped
details="${details//\\/\\\\}"
details="${details//\"/\\\"}"
echo '{"version":"'"${VERSION}"'", "sha":"'"${sha}"'", "details":"'"${details}"'"}' > manifest.json

docker buildx bake -f docker-compose-build.yml --push "${app}"

docker pull "${image}:${VERSION}"
for tag in "${VERSION_SHA}" latest; do
  docker tag "${image}:${VERSION}" "${image}:${tag}"
  docker push "${image}:${tag}"
done

if command -v trivy > /dev/null; then
  trivy image --exit-code "${CI_SCAN_EXIT_CODE}" --severity "${CI_SCAN_SEVERITY}" "${image}:${VERSION}"
fi

./ci/common/notif.sh "${app}"
