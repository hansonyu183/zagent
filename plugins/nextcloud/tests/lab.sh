#!/bin/sh
# Run against a disposable copy of the AIO image, with no production mounts.
set -eu
exec python3 "$(dirname "$0")/../../lab.py" nc sh -eu -s -- "$@" <<'LAB'
lab=$PLUGIN_LAB
export OC_PASS=$(openssl rand -hex 20)
docker run --label "zagent.lab=$NC_LAB" -d --name "$NC_LAB" -p 127.0.0.1::8443 -w /usr/src/nextcloud --entrypoint sleep ghcr.io/nextcloud-releases/aio-nextcloud:latest infinity >/dev/null
docker exec "$NC_LAB" sh -ec '
rm config/*.config.php
openssl req -x509 -nodes -newkey rsa:2048 -days 1 -subj /CN=localhost -addext subjectAltName=IP:127.0.0.1 -keyout /tmp/key -out /tmp/cert 2>/dev/null
chmod 600 /tmp/key'
docker cp "$NC_LAB:/tmp/cert" "$lab/cert"
occ() { docker exec -u www-data -e OC_PASS "$NC_LAB" php occ "$@"; }
docker exec -u www-data -e OC_PASS "$NC_LAB" sh -c 'php occ maintenance:install --database sqlite --admin-user owner --admin-pass "$OC_PASS"'
occ status
occ config:system:set trusted_domains 1 --value=127.0.0.1
occ config:system:set overwriteprotocol --value=https
occ config:system:set skeletondirectory --value=''
for u in alice bob; do occ user:add --password-from-env "$u"; done
docker exec -d -u www-data "$NC_LAB" php -d session.save_handler=files -d session.save_path=/tmp -S 127.0.0.1:8080
export NC_URL=https://$(docker port "$NC_LAB" 8443/tcp)
docker run --label "zagent.lab=$NC_LAB" -d --name "$NC_LAB-tls" --network "container:$NC_LAB" --entrypoint sleep caddy:2.11.4-alpine infinity >/dev/null
docker cp "$lab/cert" "$NC_LAB-tls:/tmp/cert"
docker cp "$NC_LAB:/tmp/key" - | docker cp - "$NC_LAB-tls:/tmp/"
printf 'https://:8443 {\n tls /tmp/cert /tmp/key\n reverse_proxy 127.0.0.1:8080\n}\n' | docker exec -i "$NC_LAB-tls" sh -c 'cat >/tmp/Caddyfile'
docker exec -d "$NC_LAB-tls" caddy run --config /tmp/Caddyfile
"$@"
LAB
