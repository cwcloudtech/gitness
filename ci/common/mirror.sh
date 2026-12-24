#!/usr/bin/env bash

REPO_PATH="${PROJECT_HOME}/gitness/"

cd "${REPO_PATH}"
git pull --rebase origin main
git push -f github main
git push -f pgitlab main
exit 0
