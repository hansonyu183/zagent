# Synthetic client inside the network-disabled sandbox. Only stdout carries RPC.
set -eu
test -f ready || exit 0
rpc() {
    echo "$1"
    read -r reply
    case "$reply" in *'"code":200'*) ;; *) exit 1;; esac
}
rpc '{"action":"claim"}'
case "$reply" in *'"data"'*) ;; *) exit 0;; esac
id=$(echo "$reply" | sed -n 's/.*"ID":\([0-9]*\).*/\1/p')
attempt=$(echo "$reply" | sed -n 's/.*"Attempt":\([0-9]*\).*/\1/p')
key="\"id\":$id,\"attempt\":$attempt"
case "$reply" in
    *'"State":"checking"'*)
        grep -qx "$id" ledger
        rpc "{$key,\"action\":\"verified\",\"evidence\":\"ledger-$id\"}"
        ;;
    *)
        rpc "{$key,\"action\":\"submit\",\"reference\":\"entry-$id\"}"
        echo "$id" >> ledger
        # Simulate losing the first response after a committed write.
        test "$(wc -l < ledger)" -gt 1 || exit 0
        rpc "{$key,\"action\":\"done\",\"evidence\":\"ack-$id\"}"
        ;;
esac
