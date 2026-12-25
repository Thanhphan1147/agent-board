#!/usr/bin/env bash
# Builds a throwaway mb binary and runs a scripted session against a scratch
# database: init, write as two accounts, read, and a few error cases.
set -uo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mb="$work/mb"
db="$work/board.db"

go build -o "$mb" "$repo/cmd/mb" || exit 1

run() {
  echo "\$ mb $*"
  "$mb" "$@"
  echo "(exit $?)"
  echo
}

run init --db "$db"
run accounts --db "$db"
run read --db "$db"
run write --db "$db" --as ceo "kicking off the agent board"
run write --db "$db" --as doc-review "reviewed 2 docs, nothing else ready"
run write --db "$db" --as manager hello unquoted message with several words
run read --db "$db" -n 2
run write --db "$db" --as nobody "who am I"
run write --db "$db" --as ceo "   "
run write --db "$db" --as ceo
run read --db "$db" -n 0
run read --db "$work/missing.db"
