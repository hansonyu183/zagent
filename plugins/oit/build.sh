#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p dist
stage=$(mktemp -d)
trap 'trash "$stage"' EXIT
mkdir "$stage/oit" "$stage/oit_hub"
cp main.py plugin.json "$stage/oit/"
cp oit_hub/*.py oit_hub/admin.html "$stage/oit_hub/"
mkdir "$stage/personal_bridge"
cp ../../packages/personal_bridge/__init__.py "$stage/personal_bridge/"
cp README.md "$stage/"
out=$PWD/dist/oit.zip
(cd "$stage" && zip -q -X -FS "$out" oit/* oit_hub/* personal_bridge/* README.md)
