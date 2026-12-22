#!/bin/sh
set -eu
cd "$(dirname "$0")"
exec python3 ../lab.py build sh -eu -s <<'BUILD'
mkdir -p dist
stage=$PLUGIN_LAB
mkdir "$stage/oit" "$stage/oit_hub"
cp main.py plugin.json "$stage/oit/"
cp oit_hub/*.py oit_hub/admin.html "$stage/oit_hub/"
mkdir "$stage/personal_bridge"
cp ../../packages/personal_bridge/__init__.py ../../packages/personal_bridge/admin.css "$stage/personal_bridge/"
cp README.md "$stage/"
out=$PWD/dist/oit.zip
(cd "$stage" && zip -q -X -FS "$out" oit/* oit_hub/* personal_bridge/* README.md)
BUILD
