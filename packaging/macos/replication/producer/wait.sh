set -euo pipefail
cd "$RUNNER_TEMP"
case "$1" in
  first) pair=AB ;;
  middle) pair=AC ;;
  final) pair='' ;;
  *) exit 2 ;;
esac
while [[ ! -f soak.exit ]]; do
  if [[ -n "$pair" ]] && grep -q "\"pair\": \"$pair\".*\"trial\": 0" evidence/events.jsonl 2>/dev/null; then
    cp evidence/events.jsonl "$1.jsonl"
    tail -2 "$1.jsonl"
    exit 0
  fi
  tail -2 evidence/probe.log
  sleep 10
done
tail -25 evidence/probe.log
test "$1" = final
test "$(cat soak.exit)" = 0
grep -q '"event": "complete"' evidence/events.jsonl
