#!/bin/sh
# install_test.sh — offline smoke checks for install.sh.
#
# Runs sh -n (POSIX syntax) plus dash -n and shellcheck when available, and
# checks how the docs set the variables of the installer.
# Does not execute the installer or hit the network.

set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")/.." && pwd)
INSTALL=$SCRIPT_DIR/install.sh

if [ ! -f "$INSTALL" ]; then
    echo "missing $INSTALL" >&2
    exit 1
fi

# 1) POSIX syntax check.
sh -n "$INSTALL"
echo "ok: sh -n"

# 2) dash strictness check (POSIX-strict shell) when available.
if command -v dash >/dev/null 2>&1; then
    dash -n "$INSTALL"
    echo "ok: dash -n"
fi

# 3) shellcheck (POSIX dialect) when available.
if command -v shellcheck >/dev/null 2>&1; then
    shellcheck -s sh "$INSTALL"
    echo "ok: shellcheck"
fi

# 4) A variable before curl never reaches the installer.
if grep -nE '^[# ]*(PROSA_VERSION|INSTALL_DIR|INSTALL_BINS)=.*(curl|\\$)' \
    "$INSTALL" "$SCRIPT_DIR/README.md" "$SCRIPT_DIR/docs/install.md" "$SCRIPT_DIR"/docs/distribution/*.md; then
    echo "put the variables after the pipe: curl ... | PROSA_VERSION=vX.Y.Z sh" >&2
    exit 1
fi
echo "ok: documented variables"

echo "all checks passed"
