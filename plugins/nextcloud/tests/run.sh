#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
: "${NC_LAB:?请通过 lab.sh 运行}" "${CONTRACTS:?}" "${QWENPAW_SOURCE:?}"
export PACKAGE="$HOME/package"
sh build.sh
sh ../oit/build.sh
unzip -q ../oit/dist/oit.zip -d "$PACKAGE"
unzip -qo dist/nextcloud.zip -d "$PACKAGE"
git -C "$QWENPAW_SOURCE" archive 9c2703f0d src packages | tar -x -C "$HOME"
export PYTHONPATH="$PACKAGE:$PWD/../oit/tests:$HOME/src"
python -P -m qwenpaw.plugins.check "$PACKAGE/nextcloud" --runtime
python -P tests/real.py
