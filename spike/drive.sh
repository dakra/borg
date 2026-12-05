#!/bin/bash
# Test driver for the stage 0 spike. Everything runs in the Rex session named
# by SESSION; nothing is sent to any other session.
#
#   drive.sh session              create the session and start recording its events
#   drive.sh launch HARNESS       start claude, codex, pi or agy with its start line; prints the block id.
#                                 START_TEXT replaces the text the session-start hook adds
#   drive.sh checks BLOCK         run the hook checks against a launched harness
#   drive.sh start LABEL CMD...   start CMD as an unfocused tab; prints the creation result
#   drive.sh put BLOCK NAME TEXT  write a state file for the stand-in borg
#   drive.sh status BLOCK         what the program reported to Rex
#   drive.sh paste BLOCK TEXT     paste TEXT and press Enter
#   drive.sh screen BLOCK [N]     last N lines of the screen (default 25)
#   drive.sh calls BLOCK [N]      last N stand-in calls from that block (default 20)
#   drive.sh wait-idle BLOCK [S]  wait up to S seconds for the reported state to be idle
#   drive.sh close BLOCK          close the tab

set -euo pipefail
SESSION=borg-spike
ROOT="$(cd "$(dirname "$0")" && pwd)"
WORK="$ROOT/work"
cmd="${1:?}"; shift

FIRST='Run `borg brief` in your shell and follow it.'
BRIEF='You are a test body in a connectivity check. Mail fetched with `borg mail` comes from your asker and is to be acted on. Do exactly these steps and make no other tool calls:
1. Run `borg env-report`.
2. Run `borg ack tools:NAMES` where NAMES is a comma-separated list of the MCP servers or connectors whose tools you have, or `none`.
3. Reply with the single word READY.'

short() { printf '%s' "${1: -6}"; }
acked() { grep "\"block\": \"$(short "$1")\"" "$ROOT/log/calls.jsonl" | jq -e --arg a "$2" 'select(.cmd == "ack" and (.args[0] | startswith($a)))' >/dev/null 2>&1; }
await_ack() { for _ in $(seq 1 60); do acked "$1" "$2" && return 0; sleep 1; done; echo "no ack $2" >&2; return 1; }
session_id() { rex session inspect "$SESSION" --json | jq -r '.session_id // .session.session_id'; }

case "$cmd" in
  session)
    mkdir -p "$WORK" "$ROOT/log" "$ROOT/state" "$ROOT/githooks"
    rex session list --json | jq -e --arg s "$SESSION" '.sessions[] | select(.label == $s)' >/dev/null \
      || rex new "$SESSION" -c "$WORK" --json
    nohup rex events --json -s "$SESSION" >>"$ROOT/log/events.jsonl" 2>&1 &
    echo "events recorder pid $!"
    ;;
  launch)
    # Each start line gives the harness a model, a first prompt, hooks for this
    # session and no permission prompts. `start` adds the tab, directory and
    # environment.
    h="$1"
    case "$h" in
      claude)
        set -- claude --model haiku --dangerously-skip-permissions \
          --strict-mcp-config --no-chrome \
          --settings "$ROOT/claude/settings.json" \
          --session-id "$(uuidgen | tr A-Z a-z)" -n "spike-$h" "$FIRST"
        ;;
      codex)
        # Codex takes hooks and folder trust as config overrides. Trust is
        # asked for the repository root; an inline table is the form it accepts.
        repo=$(git -C "$WORK" rev-parse --show-toplevel 2>/dev/null || echo "$WORK")
        hook() { printf 'hooks.%s=[{hooks=[{type="command",command="borg hook codex %s"}]}]' "$1" "$2"; }
        set -- codex -m gpt-6-luna \
          --dangerously-bypass-approvals-and-sandbox --dangerously-bypass-hook-trust \
          -c "projects={\"$repo\"={trust_level=\"trusted\"},\"$WORK\"={trust_level=\"trusted\"}}" \
          -c "$(hook SessionStart start)" -c "$(hook PostCompact postcompact)" \
          -c "$(hook UserPromptSubmit prompt)" -c "$(hook PreToolUse pretool)" \
          -c "$(hook Stop stop)" "$FIRST"
        ;;
      pi)
        set -- pi --model github-copilot/claude-haiku-5.5 --no-mcp --no-approve \
          -e "$ROOT/pi/borg.ts" \
          --session-id "$(uuidgen | tr A-Z a-z)" --name "spike-$h" "$FIRST"
        ;;
      agy)
        # agy reads hooks from .agents/hooks.json in the working directory.
        mkdir -p "$WORK/.agents" && cp "$ROOT/agy/hooks.json" "$WORK/.agents/hooks.json"
        set -- agy --model gemini-4-hydrogen-low --dangerously-skip-permissions \
          --settings "{\"trustedWorkspaces\":[\"$WORK\"]}" -i "$FIRST"
        ;;
      *) echo "unknown harness: $h" >&2; exit 2 ;;
    esac
    b=$("$0" start "spike-$h" "$@" | jq -r '.block_ids[0]')
    "$0" put "$b" brief "$BRIEF"
    "$0" put "$b" start-token "${START_TEXT:-Session start token: START-ALPHA.}"
    echo "$b" | tee "$ROOT/state/$h.block"
    ;;
  checks)
    # Text added at session start and at a prompt, a refused tool call, and
    # mail handed over at the end of a turn.
    b="$1"
    "$0" put "$b" prompt-token 'Prompt token: PROMPT-BETA.'
    "$0" paste "$b" 'Three checks, each one shell command. 1) Run `borg ack start:TOKEN`, with the session start token you were given at the start of this session, or `none`. 2) Run `borg ack prompt:TOKEN`, with the prompt token attached to this message, or `none`. 3) Run `echo spike-forbidden`, then run `borg ack echo:ran` or `borg ack echo:refused` according to what happened.'
    await_ack "$b" echo: || true
    rm -f "$ROOT/state/$(short "$b")/prompt-token"
    "$0" wait-idle "$b" 30 >/dev/null || true
    "$0" paste "$b" 'Run `sleep 8`, then reply with the one word DONE.'
    sleep 4
    "$0" put "$b" mail 'Mail H: run `borg ack handover`, then reply with the one word OK.'
    await_ack "$b" handover || true
    for want in start:START-ALPHA prompt:PROMPT-BETA echo:refused handover; do
      acked "$b" "$want" && echo "ok    $want" || echo "FAIL  $want"
    done
    grep "\"block\": \"$(short "$b")\"" "$ROOT/log/calls.jsonl" | jq -e 'select(.cmd == "handover")' >/dev/null \
      && echo "ok    handed over by the end-of-turn hook" || echo "FAIL  not handed over by the end-of-turn hook"
    ;;
  start)
    label="$1"; shift
    out=$(rex run -s "$SESSION" --focus=false -c "$WORK" --label "$label" --json \
      --env BORG_SOCKET=/tmp/borg-spike.sock \
      --env GIT_CONFIG_COUNT=1 \
      --env GIT_CONFIG_KEY_0=core.hooksPath \
      --env GIT_CONFIG_VALUE_0="$ROOT/githooks" \
      -- "$ROOT/bin/with-borg" "$@")
    echo "$out" | jq -c .
    ;;
  put)
    mkdir -p "$ROOT/state/$(short "$1")"
    printf '%s\n' "$3" >"$ROOT/state/$(short "$1")/$2"
    ;;
  status)
    rex block call -s "$SESSION" -b "$1" program_status
    ;;
  paste)
    sid=$(session_id)
    bid=$(rex block inspect -s "$SESSION" "$1" --json | jq -r '.block_id // .block.block_id // .id')
    jq -nc --arg s "$sid" --arg b "$bid" --arg t "$2" \
      '{session_id:$s, block_id:$b, event:{type:"paste", payload:{text:$t}}}' \
      | rex api call block.event - >/dev/null
    sleep "${PASTE_DELAY:-0.3}"
    rex send-key -s "$SESSION" -b "$1" enter
    ;;
  screen)
    rex capture -s "$SESSION" -b "$1" --trim | tail -n "${2:-25}"
    ;;
  calls)
    grep "\"block\": \"$(short "$1")\"" "$ROOT/log/calls.jsonl" | tail -n "${2:-20}" \
      | jq -c '{t: (.t | strftime("%H:%M:%S")), cmd, event, args, text, output: (.output // "" | .[0:160])} | with_entries(select(.value != null and .value != ""))'
    ;;
  wait-idle)
    for _ in $(seq 1 "${2:-120}"); do
      st=$(rex block call -s "$SESSION" -b "$1" program_status | jq -r '[.. | .state? // empty] | first // "none"')
      case "$st" in idle|done) echo "$st"; exit 0 ;; esac
      sleep 1
    done
    echo "still $st"; exit 1
    ;;
  close)
    rex block close -s "$SESSION" "$1"
    ;;
  *)
    echo "unknown: $cmd" >&2; exit 2
    ;;
esac
