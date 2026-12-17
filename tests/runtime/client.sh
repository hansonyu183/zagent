set -eu
cat >/workspace/h <<'SH'
#!/bin/sh
while IFS= read -r line && [ "${#line}" -gt 1 ]; do echo "$line" >> /workspace/request; done
printf 'HTTP/1.0 200 OK\r\nSet-Cookie: user=%s; Path=/; Expires=Wed, 01 Jan 2031 00:00:00 GMT\r\nContent-Type: text/plain\r\n\r\nok\n' "$MARK"
SH
chmod +x /workspace/h
export MARK=$1
rm -f request cookies
for kind in identity credential memory business session; do printf "%s" "$MARK" >"$kind"; done
mkdir -p tools
mkdir -p "tools/dep-$MARK"
cp /bin/busybox "tools/dep-$MARK/busybox"
test "$(tools/dep-"$MARK"/busybox echo "$MARK")" = "$MARK"
printf "PERSISTENT_COOKIES:TRUE\n" > /workspace/lynx.cfg
for i in 1 2; do
nc -l -p 9999 -e /workspace/h &
sleep .1
lynx -cfg=/workspace/lynx.cfg -dump -accept_all_cookies -cookie_file=/workspace/cookies -cookie_save_file=/workspace/cookies http://127.0.0.1:9999/
done
grep -q "Cookie: user=$MARK" request
grep -q "$MARK" cookies
test ! -e "tools/dep-$2"
test ! -S /var/run/docker.sock
if touch /etc/forbidden 2>/dev/null; then exit 1; fi
if mount -t tmpfs tmpfs /workspace 2>/dev/null; then exit 1; fi
