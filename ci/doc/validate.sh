#!/usr/bin/env bash

#? The site builds in each language, without any broken link

set -e

docker build --target build gitness-doc
