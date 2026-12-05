#!/bin/bash
# Wake an idle harness N times in a row. Each round puts one mail in the box,
# pastes the wake line, and counts the round as passed when the harness fetches
# the mail and acknowledges it.
#
#   wake-test.sh BLOCK [N]
#
# A round waits for the session to be at rest before the next wake: the state
# Rex reports where the harness reports one, else the stand-in's stop hook.

set -uo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
B="$1"; N="${2:-20}"
S="${B: -6}"
LOG="$ROOT/log/calls.jsonl"
WAKE='borg: mail from your asker is waiting. Run `borg mail` and do what it says.'

seen() {  # seen JQ-FILTER SINCE: a call from this block matching the filter after SINCE
  jq -e --arg b "$S" --argjson since "$2" \
    "select(.block == \$b and .t > \$since) | select($1)" "$LOG" >/dev/null 2>&1
}

at_rest() {  # at_rest SINCE
  local st
  st=$(rex block call -s borg-spike -b "$B" program_status 2>/dev/null \
    | jq -r '.records[0].state // "none"')
  case "$st" in
    done|idle) return 0 ;;
    none) seen '.cmd == "hook" and .event == "stop"' "$1" ;;
    *) return 1 ;;
  esac
}

pass=0
for i in $(seq 1 "$N"); do
  start=$(python3 -c 'import time; print(time.time())')
  "$ROOT/drive.sh" put "$B" mail "Mail $i: run \`borg ack wake-$i\`, then reply with the one word OK."
  "$ROOT/drive.sh" paste "$B" "$WAKE"
  ok=no
  for _ in $(seq 1 90); do
    if seen ".cmd == \"ack\" and .args[0] == \"wake-$i\"" "$start"; then ok=yes; break; fi
    sleep 1
  done
  fetched=no; seen '.cmd == "mail" and .text != null' "$start" && fetched=yes
  took=$(python3 -c "import time; print(round(time.time() - $start, 1))")
  echo "round $i: fetched=$fetched acked=$ok after ${took}s"
  [ "$ok" = yes ] && pass=$((pass + 1))
  for _ in $(seq 1 60); do at_rest "$start" && break; sleep 1; done
  sleep 1
done
echo "passed $pass of $N"
