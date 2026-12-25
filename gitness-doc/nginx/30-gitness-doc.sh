#!/bin/sh
# Writes the settings of the container in the built site: the contact form and the document of the
# API (config.js, like cwcloud-website), and the public address in the pages, the sitemaps and robots.txt.
set -e
cd /usr/share/nginx/html

clean() { printf '%s' "${1%/}" | tr -d '\\|&"<>'"'"'\n'; }

CWCLOUD_API_URL="$(clean "${CWCLOUD_API_URL}")"
CWCLOUD_CONTACT_FORM_ID="$(clean "${CWCLOUD_CONTACT_FORM_ID}")"
GITNESS_OPENAPI_URL="$(clean "${GITNESS_OPENAPI_URL}")"
export CWCLOUD_API_URL CWCLOUD_CONTACT_FORM_ID GITNESS_OPENAPI_URL
for file in config.js fr/config.js; do
  envsubst '${CWCLOUD_API_URL} ${CWCLOUD_CONTACT_FORM_ID} ${GITNESS_OPENAPI_URL}' < "${file}" > /tmp/config.js
  cat /tmp/config.js > "${file}"
done
rm /tmp/config.js

url="$(clean "${GITNESS_DOC_URL}")"
grep -rlF 'https://gitness-doc.invalid' . | xargs -r sed -i "s|https://gitness-doc\.invalid|${url}|g"
