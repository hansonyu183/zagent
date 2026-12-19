#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p dist
stage=$(mktemp -d)
trap 'trash "$stage"' EXIT
mkdir "$stage/nextcloud"
cp main.py plugin.json "$stage/nextcloud/"
mkdir "$stage/nextcloud_hub"
cp nextcloud_hub/*.py "$stage/nextcloud_hub/"
mkdir "$stage/personal_bridge"
cp ../../packages/personal_bridge/__init__.py "$stage/personal_bridge/"
cp README.md "$stage/"
out=$PWD/dist/nextcloud.zip
(cd "$stage" && zip -q -X -FS "$out" nextcloud/* nextcloud_hub/* personal_bridge/* README.md)
