#!/bin/sh
# One-time setup after cloning: turn on the repository's git hooks.
#
#   pre-commit  gofmt and cargo fmt on staged files (fast)
#   commit-msg  conventional commit with a scope
#   pre-push    scripts/check.sh, the full gate
set -eu

cd "$(dirname "$0")/.."

git config core.hooksPath .githooks
echo "git hooks enabled from .githooks/"
