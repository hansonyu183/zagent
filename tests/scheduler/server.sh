#!/bin/sh
# One-time setup inside the empty za55boot guest. Discard VM after the replay.
set -eu
umask 077
test "$(hostname -s)" = colima-za55boot
cd ~/za55
sh tests/scheduler/guest.sh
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
