claim
test -n "$id" || exit 0
case "$reply" in
    *'"Plan":"pending"'*'"Attempt":1,'*)
        case "$reply" in
            *'"Task":"pending"'*|*'"Task":"buyer: check payment status"'*) ;;
            *) exit 1 ;;
        esac
        echo "$id" >> checkpoint
        rpc "{\"action\":\"wait\",\"id\":$id,\"attempt\":1,\"progress\":\"awaiting\"}"
        ;;
    *'"Plan":"pending"'*'"Attempt":2,'*)
        test "$(cat checkpoint)" = "$id"
        finish "$id" 2
        ;;
    *'"Plan":"probe"'*'"Attempt":1,'*)
        pending=$(cat checkpoint)
        rpc "{\"action\":\"status\",\"id\":$pending}"
        case "$reply" in
            *'"State":"waiting"'*'"Attempt":1,'*'"Progress":"awaiting"'*) ;;
            *) exit 1 ;;
        esac
        finish "$id"
        claim
        test -z "$id"
        touch empty
        ;;
    *) exit 1 ;;
esac
