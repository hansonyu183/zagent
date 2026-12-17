#!/bin/sh
# Inside a disposable Linux VM. Only the offline PostgreSQL image is preloaded.
set -eu
umask 077
test -z "$(docker ps -aq)"
test -z "$(docker volume ls -q)"
test "$(docker image ls -aq | sort -u)" = "$(docker image ls -q za52:pg)"
export ZAGENT_SOCKET=/var/run/docker.sock
export PATH="$PWD/bin:$PATH" PGUSER=postgres PGDATABASE=postgres
root=$(mktemp -d)
export TMPDIR=$root HOME=$root PGHOST=$root/socket
mkdir "$PGHOST" "$root/data"
# Server and native clients use the unprivileged guest UID and a private socket.
cid=$(docker run -d --pull never --network none --user "$(id -u):$(id -g)" \
    -v "$PGHOST:/var/run/postgresql" -v "$root/data:$root/data" \
    -e POSTGRES_HOST_AUTH_METHOD=trust -e PGDATA=/tmp/data za52:pg -c listen_addresses='')
trap 'docker rm -fv "$cid" >/dev/null; rm -rf "$root"' EXIT
export cid
cat >"$root/pg-client" <<'SH'
#!/bin/sh
exec docker exec -i -e PGUSER -e PGDATABASE "$cid" "${0##*/}" "$@"
SH
chmod 700 "$root/pg-client"
for client in createdb pg_restore psql; do ln -s pg-client "$root/$client"; done
export PATH="$root:$PATH"
for i in $(seq 1 60); do
    if docker exec "$cid" sh -ec 'test "$(cat /proc/1/comm)" = postgres && pg_isready -U postgres' >/dev/null; then
        exec_ready=1
        break
    fi
    sleep 0.5
done
test "${exec_ready:-0}" = 1
python3 -B tests/recovery/new_server.py
