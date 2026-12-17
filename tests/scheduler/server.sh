#!/bin/sh
# One-time setup inside the empty za55boot guest. Discard VM after the replay.
set -eu
umask 077
test "$(hostname -s)" = colima-za55boot
cd ~/za55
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
mkdir -p ~/.config/systemd/user
for svc in manager worker; do
(
cat <<'END'
[Unit]
StartLimitIntervalSec=0
[Service]
WorkingDirectory=%h/za55
Environment=PGHOST=%h/za55/socket PGUSER=postgres PGDATABASE=postgres ZAGENT_SOCKET=/var/run/docker.sock
Restart=on-failure
RestartSec=1
END
if [ "$svc" = manager ]; then
 echo 'EnvironmentFile=%h/za55/manager.env'
 echo 'ExecStart=%h/za55/kit/zagent'
else
 echo 'ExecStart=/usr/bin/python3 -B tests/scheduler/server.py worker'
fi
echo '[Install]'
echo 'WantedBy=default.target'
) > ~/.config/systemd/user/za55-$svc.service
done
systemctl --user daemon-reload
systemctl --user enable --now za55-manager za55-worker
