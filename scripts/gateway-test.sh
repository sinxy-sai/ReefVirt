#!/usr/bin/env bash
set -euo pipefail
dir=$(mktemp -d)
runtime= gateway=
cleanup(){
 for pid in "$gateway" "$runtime";do if [[ -n $pid ]];then kill -TERM "$pid" 2>/dev/null || true;wait "$pid" || true;fi;done
 rm -rf -- "$dir"
}
trap cleanup EXIT
ctl(){ bin/reefctl -socket "$dir/state/reef.sock" "$@"; }
start(){
 bin/reefvirtd -state "$dir/state" -gateway &
 gateway=$!
 for _ in {1..100}; do if ctl list >/dev/null 2>&1;then return;fi;sleep .05;done
 return 1
}
bin/reefvirtd -runtime -state "$dir/state" -vm "${MINNOWVM:?}" -images "${IMAGES:?}" &
runtime=$!
for _ in {1..100};do [[ -S "$dir/state/runtime.sock" ]] && break;sleep .05;done
start
printf '%s' '{"id":"demo","name":"demo","project":"p","network":"n","memoryMiB":16,"diskMiB":2,"image":"harbor.bin"}' >"$dir/demo.json"
ctl define "$dir/demo.json"
ctl start demo
before=$(ctl show demo | grep '"pid"')
kill -TERM "$gateway";wait "$gateway";gateway=
start
[[ $(ctl show demo | grep '"pid"') == "$before" ]]
ctl drain
ctl stop demo
if ctl start demo;then exit 1;fi
ctl activate
ctl start demo
