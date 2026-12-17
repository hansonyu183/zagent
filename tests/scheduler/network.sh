probe() {
    test "$(echo ping | nc -w 1 127.0.0.1 18552)" = synthetic
}
claim
test -n "$id" || exit 0
case "$reply" in
    *'"Attempt":1,'*)
        until probe; do sleep 0.2; done
        rpc "{\"action\":\"progress\",\"id\":$id,\"attempt\":1,\"progress\":\"online\"}"
        while probe; do sleep 0.2; done
        rpc "{\"action\":\"network\",\"id\":$id,\"attempt\":1,\"progress\":\"interrupted\"}"
        ;;
    *'"Attempt":2,'*'"Progress":"interrupted"'*)
        probe
        rpc "{\"action\":\"submit\",\"id\":$id,\"attempt\":2,\"reference\":\"entry-$id\"}"
        finish "$id" 2
        ;;
    *) exit 1 ;;
esac
