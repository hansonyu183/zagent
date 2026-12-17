# Unlike tests/recovery/integration.bash the driver provisions its own PostgreSQL and ports.
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za49.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD "$1")
mkdir "$tmp/src"
git archive "$tree" | tar -xf - -C "$tmp/src"
mkdir "$tmp/source"
git -C "${OIT_SRC:-../oit-go}" archive "$2" | tar -xf - -C "$tmp/source"
export OIT_SRC="$tmp/source"
cd -P "$tmp/src"
cp tests/recovery/testdata/task.go internal/scheduler/task.go
