# Synthetic sandbox client. Block only on the replay controller's local gates.
blocked() {
    claim
    test -z "$id"
    rpc "{\"action\":\"progress\",\"id\":$first,\"attempt\":1,\"progress\":\"$1\"}"
}
gate() {
    while ! test -f "$1"; do sleep 0.2; done
}

claim
test -n "$id" || exit 0
first=$id
case "$reply" in
    *'"Plan":"rated"'*) gate rated ;;
    *'"Plan":"single"'*)
        blocked serial
        gate pair
        claim
        second=$id
        test -n "$second"
        blocked dual
        gate finish
        finish "$second"
        ;;
    *'"Plan":"period"'*)
        # Two independent workers, one serialized RPC stream.
        gate complete-period &
        left=$!
        while :; do
            claim
            test -z "$id" || break
            sleep 0.2
        done
        second=$id
        gate complete-period &
        right=$!
        gate probe-period
        kill -0 "$left" "$right"
        blocked parallel
        wait "$left"
        wait "$right"
        finish "$first"
        finish "$second"
        claim
        test -n "$id"
        finish "$id"
        exit 0
        ;;
    *'"Plan":"busy"'*)
        gate probe
        blocked full
        gate release
        ;;
esac
finish "$first"
