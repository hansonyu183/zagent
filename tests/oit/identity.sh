#!/usr/bin/env bash
set -euo pipefail
if [[ ${1:-} == restart || ${1:-} == restart-freehand ]]; then
  repo=$(cd "$(dirname "$0")/../.." && pwd)
  export ZA52_PORT=39553
  source "$(dirname "$0")/../recovery/integration.bash" 3c0ff5d4e804cfce4d8ed3ea3c742b25e6feb133 7c31386c0200c1d895a436dac12e310b9c5b155e
  cp tests/recovery/testdata/task.go internal/scheduler/task.go
  export ZA53_TEST=TestQueuedRestart
  if [[ $1 == restart-freehand ]]; then
    export ZA53_TEST=TestFreehandRestart ZA53_REVOKE=west
    [[ -z ${ZA53_CHANGE:-} && -S ${ZAGENT_SOCKET:?dedicated engine required} ]]
    export DOCKER_HOST="unix://$ZAGENT_SOCKET" ZAGENT_FREEHAND_GATEWAY=https://gateway.test/v1
    unset DOCKER_CONTEXT
    [[ -z $(docker ps -aq) ]]
    ZAGENT_IMAGE=$(docker image inspect -f '{{.Id}}' za53:host)
    export ZAGENT_IMAGE
    git -C "$repo" archive 1f480bf687483c1ea85f5da6f066f5076901f956 internal/taskclient | tar -xf -
    cp tests/oit/testdata/freehand_restart.go internal/oit/freehand_restart_test.go
  fi
  go vet -tags collaboration ./internal/oit
  tests/oit/identity.sh registered | tee "$tmp/result"
  grep -q "^--- PASS: $ZA53_TEST " "$tmp/result"
  exit 0
fi
cd "$(dirname "$0")/../.."
: "${PGHOST:?use an isolated local PostgreSQL instance}"
case "${1:-identity}" in
  personnel)
    for change in employee east west departure; do
      ZA53_CHANGE="$change" tests/oit/identity.sh restart
    done
    exit 0
    ;;
  registered) export ZA39_PORT="${ZA52_PORT:?run tests/oit/identity.sh restart}" ZA53_RESTART=1; suite=(-tags collaboration -run "^${ZA53_TEST}$" ./internal/oit) ;;
  identity) export ZA39_PORT=39319; suite=(./internal/oit) ;;
  payables) export ZA39_PORT=39497 ZA43_PAYABLES=1; suite=(-run '^TestOnlinePayables$' ./internal/oit) ;;
  dispatch) export ZA39_PORT="${ZA52_PORT:?run tests/oit/dispatch.sh}"; suite=(-tags collaboration -run '^TestPersonnelDispatch$' ./internal/organization) ;;
  monitor)
    export ZA39_PORT=39548 ZA48_MONITOR=1
    suite=(-run '^TestMonitorBatches$' ./tests/oit)
    set -- dx  # Same revision checks, ledger and features as the DX suite.
    ;;
  dx) export ZA39_PORT=39498 ZA43_DX=1; suite=(-run '^TestOnlineDX$' ./internal/oit) ;;
  login) export ZA39_PORT=39496; suite=(-run '^TestLoginCatalog$' ./internal/oit) ;;
  contracts) export ZA39_PORT=39435; suite=(-run '^(TestLiveGrant|TestBrowserGuards|TestContractSync)$' ./internal/oit ./cmd/oit-tools) ;;
  agent|freehand)
    export ZA39_PORT=39434
    suite=(-run '^TestFreehandAB$' ./internal/oit)
    if [[ $1 == agent ]]; then
      export ZA39_PORT=39499
      suite=(-run '^TestFreehandOnline$' ./internal/oit)
    fi
    ;;
  sandbox)
    : "${ZA43_SOCKET:?set a dedicated test Docker socket}"
    export ZA39_PORT=39433
    suite=(-run '^TestSandboxAB$' ./internal/oit)
    ;;
  employee-ab)
    : "${ZA46_EMPLOYEE_BIN:?run tests/oit/employee.sh}"
    export ZA39_PORT=39494
    suite=(-run '^TestABEmployeeDelivery$' ./internal/oit)
    ;;
  reference) export ZA39_PORT=39495 ZA43_REFERENCE=1; suite=(-run '^TestABReference$' ./internal/oit) ;;
  wait) export ZA39_PORT=39493 ZA43_WAIT=1; suite=(-run '^TestABWaitRestart$' ./internal/oit) ;;
  recovery) export ZA39_PORT=39552; suite=(-run '^TestOITRecovery$' ./internal/recovery) ;;
  configuration) export ZA39_PORT=39526 ZAGENT_CONFIG_RESTORE_TEST=1; suite=(-run '^TestConfigurationRecovery$' ./internal/recovery) ;;
  *) exit 2 ;;
esac
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za39.XXXXXXXX")
db="za39_$$_$RANDOM"
created=()
container= image=
cleanup() {
  if [[ -n $container ]]; then "${engine[@]}" rm -fv "$container"; fi
  if [[ -n $image ]]; then "${engine[@]}" image rm "$image"; fi
  for name in ${created[@]+"${created[@]}"}; do dropdb "$name"; done
  rm -r "$tmp"
}
trap cleanup EXIT
if [[ ${1:-identity} == freehand || ${1:-} == agent || ${2:-} == freehand ]]; then
  export DOCKER_HOST="unix://${ZA43_SOCKET:?set a dedicated test Docker socket}"
  unset DOCKER_CONTEXT
  engine=(docker -H "unix://$ZA43_SOCKET")
  container=$("${engine[@]}" run --pull=never -d --init --name zagent-buyer --label com.zagent.agent=buyer \
    --network none --cap-drop ALL --security-opt no-new-privileges --memory 512m --pids-limit 128 \
    za43:freehand)
  export ZA43_FREEHAND="$container"
elif [[ ${1:-identity} == sandbox ]]; then
  engine=(docker -H "unix://$ZA43_SOCKET")
  GOOS=linux CGO_ENABLED=0 go build -o "$tmp/client" ./tests/oit/client
  chmod 0555 "$tmp/client"
  image=$(COPYFILE_DISABLE=1 tar -C "$tmp" -cf - client | "${engine[@]}" import -)
  container=$("${engine[@]}" run -d --name zagent-buyer --label com.zagent.agent=buyer \
    --network none --read-only --cap-drop ALL --security-opt no-new-privileges \
    --user 10001:10001 --memory 128m --cpus 0.5 --pids-limit 64 "$image" /client)
  export ZA43_CONTAINER="$container"
fi
databases=("$db" "${db}_grants")
if [[ ${ZA53_TEST:-} == TestFreehandRestart ]]; then
  databases+=("${db}_inbox")
  go build -o "$tmp/" ./cmd/zagent-first-install
  # The installed runtime validator resolves its adapter from the repository root.
  go test -race -tags collaboration -c -o "$tmp/driver" ./internal/oit
fi
if [[ ${1:-} != login ]]; then databases+=("${db}_east" "${db}_west"); fi
for name in "${databases[@]}"; do
  createdb "$name"
  created+=("$name")
done
if [[ "${1:-}" == recovery ]]; then
  go build -race -o "$tmp/ab-check" ./cmd/zagent-ab-check
fi
psql -XqAt -d "$db" -c 'SELECT version()'
case "${1:-identity}" in
  identity|registered|sandbox|agent|freehand|contracts|dx|login|payables|wait|employee-ab|reference)
    export OIT_RELEASE_REPO="$(cd "${OIT_SRC:-../oit-go}" && pwd)"
    if [[ ${1:-} == registered ]]; then
      go build -race -o "$tmp/" ./cmd/oit-tools
    elif [[ ${1:-} == wait || ${1:-} == employee-ab ]]; then
      go build -race -tags oit_wait -o "$tmp/" ./cmd/oit-tools ./cmd/zagent
    elif [[ ${1:-} == reference || -n $container ]]; then
      go build -race -o "$tmp/" ./cmd/oit-tools ./cmd/zagent
    else
      go build -o "$tmp/" ./cmd/oit-tools ./cmd/zagent
    fi
    ;;
esac
if [[ ${1:-} == employee-ab ]]; then
  go test -race -c -tags oit_wait -o "$tmp/evidence" ./cmd/oit-tools
  go test -race -c -o "$tmp/decision" ./internal/management
fi
(cd "${OIT_SRC:-../oit-go}" && go build -mod=readonly -o "$tmp/oit" ./cmd/oit)
build=$(go version -m "$tmp/oit" | grep -E 'go1\.|vcs\.')
echo "$build"
if [[ ${1:-identity} == registered || ${1:-identity} == agent || ${1:-identity} == contracts || ${1:-} == dx || ${1:-} == login || ${1:-} == payables ]]; then
  grep -Fq "vcs.revision=$(git -C "$OIT_RELEASE_REPO" rev-parse HEAD)" <<<"$build"
  grep -Fq 'vcs.modified=false' <<<"$build"
fi
if [[ ${1:-} == login || ${1:-} == agent ]]; then
  ledger=za35 schema=za35
  if [[ $1 == agent ]]; then ledger=east schema=isolated; fi
  [[ -S ${ZA43_LOGIN:?run tests/oit/login_catalog.sh} ]]
  cat >"$tmp/config" <<JSON
{"listen":"127.0.0.1:$ZA39_PORT","ledgers":[{"id":"$ledger","driver":"mysql","schema":"$schema",
"dsn":"probe:localonly@unix($ZA43_LOGIN)/$schema","timeZone":"Asia/Shanghai",
"browserVouchers":true,"isolatedDrafts":true,"isolatedPosting":true}]}
JSON
else
psql -Xq -d "${db}_east" -v ON_ERROR_STOP=1 -v amount=11.25 -f tests/oit/identity.sql
psql -Xq -d "${db}_west" -v ON_ERROR_STOP=1 -v amount=22.50 -f tests/oit/identity.sql
features=
if [[ ${1:-} == dx ]]; then
  psql -Xq -d "${db}_east" -v ON_ERROR_STOP=1 -f tests/oit/online_dx.sql
  features=',"partyLedgers":true'
fi
if [[ ${1:-} == payables ]]; then
  psql -Xq -d "${db}_east" -v ON_ERROR_STOP=1 -f tests/oit/ds_012.sql
  features=',"reports":true,"partyLedgers":true'
fi
cat >"$tmp/config" <<JSON
{"listen":"127.0.0.1:$ZA39_PORT","ledgers":[
{"id":"east","driver":"postgres","schema":"isolated","dsn":"dbname=${db}_east"$features},
{"id":"west","driver":"postgres","schema":"isolated","dsn":"dbname=${db}_west"}]}
JSON
fi
psql -Xq -d "${db}_grants" -v ON_ERROR_STOP=1 -f "${OIT_SRC:-../oit-go}/internal/agentgrant/schema.sql"
export ZA39_DATABASE="$db" ZA39_BIN="$tmp"
if [[ ${ZA53_TEST:-} == TestFreehandRestart ]]; then
  "$tmp/driver" -test.v -test.run "^$ZA53_TEST$" -test.timeout=100s
else
  go test -count=1 -race -v "${suite[@]}"
fi
