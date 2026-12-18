# Sourced after rpc.sh in the installed, disconnected Freehand sandbox.
claim
test -n "$id"
if ! test -f ledger; then
    rpc "{\"action\":\"submit\",\"id\":$id,\"attempt\":1,\"reference\":\"entry-$id\"}"
    echo "$id" > ledger
    while ! test -f retry; do sleep 0.1; done
    echo '{"action":"claim"}'
    read -r reply
    test "$reply" = '{"code":409}'
    rpc "{\"action\":\"progress\",\"id\":$id,\"attempt\":1,\"progress\":\"paused\"}"
    exit 0
fi
case "$reply" in
    *'"State":"checking"'*'"Attempt":2'*'"Progress":"paused"'*"\"Reference\":\"entry-$id\""*)
        test "$(cat ledger)" = "$id"
        rpc "{\"action\":\"verified\",\"id\":$id,\"attempt\":2,\"evidence\":\"checked-$id\"}"
        claim
        test -n "$id"
        finish "$id"
        ;;
    *) exit 1 ;;
esac
