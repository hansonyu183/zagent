#!/bin/sh
set -eu
cd "$(dirname "$0")"
exec python3 ../lab.py build sh -eu -s <<'BUILD'
mkdir -p dist
stage=$PLUGIN_LAB
mkdir "$stage/nextcloud"
cp main.py plugin.json "$stage/nextcloud/"
mkdir "$stage/nextcloud_hub"
cp nextcloud_hub/*.py nextcloud_hub/admin.html "$stage/nextcloud_hub/"
mkdir "$stage/personal_bridge"
cp ../../packages/personal_bridge/__init__.py ../../packages/personal_bridge/admin.css "$stage/personal_bridge/"
cp README.md "$stage/"
out=$PWD/dist/nextcloud.zip
(cd "$stage" && zip -q -X -FS "$out" nextcloud/* nextcloud_hub/* personal_bridge/* README.md)
BUILD
