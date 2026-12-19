#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
: "${OIT_SOURCE:?}" "${MYSQL_HOME:?}"
sh build.sh
if [ "$(uname)" = Darwin ]; then
    export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/Library/Caches/ms-playwright}"
else
    export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-${XDG_CACHE_HOME:-$HOME/.cache}/ms-playwright}"
fi
export GOMODCACHE="$(cd "$OIT_SOURCE" && go env GOMODCACHE)"
exec python3 ../lab.py oit sh -eu -s <<'LAB'
lab=$PLUGIN_LAB
export OIT_PACKAGE="$lab/package" OIT_BINARY="$lab/oit"
unzip -q dist/oit.zip -d "$OIT_PACKAGE"
export PYTHONPATH="$OIT_PACKAGE"
# 避免 Python 优先导入当前源码目录的 oit_hub
python -P -m pytest -q -o cache_dir="$lab/pytest" tests
(cd "$OIT_SOURCE" && go build -o "$OIT_BINARY" ./cmd/oit)
python tests/real.py
LAB
