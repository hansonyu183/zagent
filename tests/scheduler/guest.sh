#!/bin/sh
# Shared fixture inside an empty, disposable #55 guest.
set -eu
umask 077
case "$(hostname -s)" in
    colima-za55boot|colima-za55rated) ;;
    *) exit 1 ;;
esac
export DOCKER_HOST=unix:///var/run/docker.sock
test -z "$(docker ps -aq)"
mkdir socket pgdata
docker run -d --pull never --network none --user "$(id -u):$(id -g)" \
    --restart always --name za55pg -v "$PWD/socket:/var/run/postgresql" \
    -v "$PWD/pgdata:/var/lib/postgresql" -e PGDATA=/var/lib/postgresql/za55 \
    -e POSTGRES_HOST_AUTH_METHOD=trust za55:pg -c listen_addresses=''
cat > kit/psql <<'SH'
#!/bin/sh
exec docker exec -i -e PGUSER=postgres -e PGDATABASE=postgres za55pg psql "$@"
SH
chmod 700 kit/psql
printf 'ZAGENT_PASSWORD=%s\nZAGENT_PORT=18838\nZAGENT_IMAGE=za47:alpine\n' "$(python3 -c 'import secrets;print(secrets.token_hex())')" > manager.env
