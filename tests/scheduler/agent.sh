test -f ready || exit 0
claim
case "$reply" in *'"data"'*) ;; *) exit 0;; esac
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
