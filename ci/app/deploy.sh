#!/usr/bin/env bash

#? Upgrades the deployments of ci/app/upgrades/<branch>.json to the version just delivered

set -e

source ./ci/app/compute-env.sh

registry_login

python3 ./ci/app/upgrade-version.py
