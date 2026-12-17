# Synthetic sandbox client. Block only on the replay controller's local gates.
blocked() {
    claim
    test -z "$id"
    rpc "{\"action\":\"progress\",\"id\":$first,\"attempt\":1,\"progress\":\"$1\"}"
}
gate() {
    while ! test -f "$1"; do sleep 0.2; done
}
finish() {
    echo "$1" >> ledger
    rpc "{\"action\":\"done\",\"id\":$1,\"attempt\":1,\"evidence\":\"ledger-$1\"}"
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
    *'"Plan":"busy"'*)
        gate probe
        blocked full
        gate release
        ;;
esac
finish "$first"
