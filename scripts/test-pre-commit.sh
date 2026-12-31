#!/usr/bin/env bash
#
# Tests for .githooks: what the commit hook fixes, adds and refuses, and that
# turning it on leaves a clone's own hooks alone. Runs in a throwaway
# repository, with the ESLint installed in apps/web.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
touch "$TMP/out"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com
fail=0

check() { # <label> <expected> <actual>
  if [ "$2" = "$3" ]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: expected [$2], got [$3]"
    cat "$TMP/out"
    fail=1
  fi
}
commit() { git commit -qm test "$@" >"$TMP/out" 2>&1 && echo committed || echo refused; }
reset() { git reset -q --hard; }

git init -q "$TMP/repo"
cd "$TMP/repo"
mkdir -p 'apps/web/src/$id'
cp -R "$ROOT/.githooks" .
cp "$ROOT/apps/web/eslint.config.mjs" "$ROOT/apps/web/package.json" apps/web/
ln -s "$ROOT/apps/web/node_modules" apps/web/node_modules
echo node_modules > .gitignore
file='apps/web/src/$id/a.ts'
echo 'export const a = 1' > "$file"
git add -A
git commit -qm base

# ── Turning it on ─────────────────────────────────────────────────────────────
hook=.git/hooks/pre-commit
rm -f "$hook"
(cd apps/web && npm run --silent prepare 2>/dev/null)
check "the hook is turned on" yes "$([ -x "$hook" ] && echo yes)"
check "core.hooksPath is left alone" "" "$(git config core.hooksPath || true)"
check "a second install says nothing" "" "$(.githooks/install.sh)"
mv "$hook" "$TMP/ours"
echo '#!/bin/sh' > "$hook"
check "a hook of one's own is said to need the call" yes "$(.githooks/install.sh | grep -q 'call .githooks/pre-commit' && echo yes)"
check "and is kept" '#!/bin/sh' "$(cat "$hook")"
mv "$TMP/ours" "$hook"
mkdir "$TMP/own"
git config core.hooksPath "$TMP/own"
check "a core.hooksPath already set is said to need the call" yes "$(.githooks/install.sh | grep -q 'call .githooks/pre-commit' && echo yes)"
check "and nothing is written there" "" "$(ls "$TMP/own")"
git config --unset core.hooksPath

# ── Committing ────────────────────────────────────────────────────────────────
printf 'export function f() {\n  let b = 2\n  return b\n}\n' > "$file"
git add -A
check "a problem ESLint can fix is committed" committed "$(commit)"
check "fixed" "  const b = 2" "$(git show "HEAD:$file" | sed -n 2p)"
check "with nothing left over" "" "$(git status --short)"

sed -i.bak 's/const b/let b/' "$file" && rm "$file.bak"
git add -A
check "a change the fixes undo makes no empty commit" refused "$(commit)"
reset

main=$(git symbolic-ref --short HEAD)
git checkout -q -b other
sed -i.bak 's/const b/let b/' "$file" && rm "$file.bak"
git commit -qam other --no-verify
git checkout -q "$main"
git merge -q --no-ff --no-commit other >/dev/null
check "a merge the fixes undo is still committed" committed "$(commit)"

echo 'const unused = 1' >> "$file"
git add -A
check "a problem ESLint cannot fix is refused" refused "$(commit)"
reset

printf 'export function helper() { return 1 }\nexport function Part() { return null }\n' > "${file}x"
git add -A
check "a warning alone is refused" refused "$(commit)"
check "for that warning" yes "$(grep -q '0 errors, 1 warning' "$TMP/out" && echo yes)"
git commit -qm bad --no-verify
echo '// changed' >> apps/web/eslint.config.mjs
git add -A
check "new rules are checked against every file" refused "$(commit)"
git reset -q --hard HEAD~1

echo 'export const c = 3' >> "$file"
git add -A
echo 'export const d = 4' >> "$file"
check "a file staged in part is refused" refused "$(commit)"
check "and nothing more is staged" "" "$(git diff --cached | grep 'd = 4' || true)"
reset

printf 'export function g() {\n  let e = 5\n  return e\n}\n' > "$file"
check "git commit <path> refuses what it would fix" refused "$(commit "$file")"
check "and leaves the file as it is" "  let e = 5" "$(sed -n 2p "$file")"
reset

git rm -q "$file"
check "a deleted file is committed" committed "$(commit)"

rm apps/web/node_modules
echo text > README.md
git add -A
check "a commit outside the console needs no ESLint" committed "$(commit)"
mkdir -p apps/web/src
echo 'export const h = 1' > apps/web/src/h.ts
git add -A
check "one in the console does" refused "$(commit)"
reset

git rm -rq .githooks
check "a branch without the hook commits freely" committed "$(commit)"

exit "$fail"
