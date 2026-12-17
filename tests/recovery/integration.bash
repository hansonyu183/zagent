# Sourced by recovery tests with ZAgent dependency and oit-go commits.
cd "$(dirname "$0")/../.."
[[ ${PGHOST:-} == 127.0.0.1 && -n ${PGPORT:-} && -n ${ZA52_PORT:-} ]]
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za52.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD "$1")
mkdir "$tmp/src"
git archive "$tree" | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach "$2"
cd -P "$tmp/src"
