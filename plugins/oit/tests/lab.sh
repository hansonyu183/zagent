#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
: "${OIT_SOURCE:?}"
case "${1:-full}" in
    admin) ;;
    full) : "${MYSQL_HOME:?}"; export GOMODCACHE="$(cd "$OIT_SOURCE" && go env GOMODCACHE)" ;;
    *) exit 2 ;;
esac
sh build.sh
if [ "$(uname)" = Darwin ]; then
    export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/Library/Caches/ms-playwright}"
else
    export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-${XDG_CACHE_HOME:-$HOME/.cache}/ms-playwright}"
fi
exec python3 ../lab.py oit sh -eu -s -- "${1:-full}" <<'LAB'
lab=$PLUGIN_LAB
export OIT_PACKAGE="$lab/package" OIT_BINARY="$lab/oit"
unzip -q dist/oit.zip -d "$OIT_PACKAGE"
export PYTHONPATH="$OIT_PACKAGE"
# 避免 Python 优先导入当前源码目录的 oit_hub
if [ "$1" = admin ]; then
    exec python -P -m pytest -q -o cache_dir="$lab/pytest" tests/test_plugin.py tests/test_rotation.py
fi
python -P -m pytest -q -o cache_dir="$lab/pytest" tests
(cd "$OIT_SOURCE" && go build -o "$OIT_BINARY" ./cmd/oit)
python tests/real.py
LAB
