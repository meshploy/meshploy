#!/bin/sh
# Run by npm install in apps/web: makes the clone's own pre-commit hook call the
# one of the branch checked out. core.hooksPath is left alone: set to a folder
# of the repository, it would silence the clone's hooks, and let any branch run
# code just by being checked out.
if own=$(git config core.hooksPath); then
  echo "core.hooksPath is $own: call .githooks/pre-commit from its pre-commit to lint your commits."
  exit 0
fi
dir=$(git rev-parse --git-path hooks) || exit 0
hook=$dir/pre-commit
if [ ! -e "$hook" ]; then
  mkdir -p "$dir"
  cat > "$hook" <<'EOF'
#!/bin/sh
[ ! -x .githooks/pre-commit ] || exec .githooks/pre-commit
EOF
  chmod +x "$hook"
elif ! grep -q '\.githooks/pre-commit' "$hook"; then
  echo "You have a pre-commit hook: call .githooks/pre-commit from it to lint your commits."
fi
