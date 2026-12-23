#!/bin/sh
# Writes the public address in the static tags of the page (canonical, Open Graph).
set -e
url=$(printf '%s' "${GITNESS_EXTERNAL_URL%/}" | sed 's/[\\|&"<>]//g')
sed -i "s|\${GITNESS_EXTERNAL_URL}|${url}|g" /usr/share/nginx/html/index.html
