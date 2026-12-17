# Only stdout carries RPC. An empty claim leaves id empty.
set -eu
rpc() {
    echo "$1"
    read -r reply
    case "$reply" in *'"code":200'*) ;; *) exit 1;; esac
}
claim() {
    rpc '{"action":"claim"}'
    id=$(echo "$reply" | sed -n 's/.*"ID":\([0-9]*\).*/\1/p')
}
