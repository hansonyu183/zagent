claim
test -n "$id" || exit 0
number=$(echo "$reply" | sed -n 's/.*"Task":"\(AB-1[0-9]\)".*/\1/p')
test -n "$number"
printf '{"action":"call","module":"sup","ledger":"west","tool":"sup.v_ab.by-number","number":"%s"}\n' "$number" > request
rpc "{\"action\":\"progress\",\"id\":$id,\"attempt\":1,\"progress\":\"ready\"}"
while ! test -s result; do sleep 0.05; done
finish "$id"
