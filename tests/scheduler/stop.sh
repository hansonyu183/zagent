# One claim per client, as in the #47 recovery replay.
claim
test -n "$id" || exit 0
case "$reply" in
    *'"Plan":"watch"'*'"State":"running"'*'"Attempt":1,'*)
        finish "$id"
        ;;
    *'"State":"running"'*'"Attempt":1,'*)
        echo "$id" >> checkpoint
        rpc "{\"action\":\"progress\",\"id\":$id,\"attempt\":1,\"progress\":\"prepared\"}"
        # The controller interrupts this step before submission.
        exec sleep 120
        ;;
    *'"State":"checking"'*'"Attempt":2,'*'"Progress":"prepared"'*'"Reference":""'*)
        test "$(cat checkpoint)" = "$id"
        test ! -e ledger
        rpc "{\"action\":\"absent\",\"id\":$id,\"attempt\":2,\"evidence\":\"absent-$id\"}"
        ;;
    *'"State":"running"'*'"Attempt":3,'*'"Progress":"prepared"'*"\"Evidence\":\"absent-$id\""*)
        rpc "{\"action\":\"submit\",\"id\":$id,\"attempt\":3,\"reference\":\"entry-$id\"}"
        finish "$id" 3
        ;;
    *) exit 1 ;;
esac
