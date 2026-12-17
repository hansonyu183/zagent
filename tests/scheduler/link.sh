# Both endpoints live only on this container's loopback. Keep the source
# available while interrupting the relay, never the scheduler's stdio.
set -eu
printf '#!/bin/sh\nread -r line\necho synthetic\n' > source
printf '#!/bin/sh\nexec nc -w 1 127.0.0.1 18551\n' > relay
chmod +x source relay
nc -lk -s 127.0.0.1 -p 18551 -e /workspace/source &
set -- nc -lk -s 127.0.0.1 -p 18552 -e /workspace/relay
"$@" &
pid=$!
while ! test -f cut; do sleep 0.1; done
kill "$pid"
wait "$pid" || :
while ! test -f reconnect; do sleep 0.1; done
exec "$@"
