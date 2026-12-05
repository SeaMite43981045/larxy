#!/usr/bin/env bash
#
# Builds larxy with the version taken from the git tag instead of typed by hand.
#
#   ./scripts/build.sh                  # frontend + binary
#   ./scripts/build.sh --skip-web       # binary only (Go changes)
#   ./scripts/build.sh --out /tmp/larxy # choose the output path
#
# The version comes from `git describe --tags --always --dirty`, so a binary built
# on a tagged commit reports the tag, one built between tags reports the commit,
# and one built on a dirty tree says so. Typing the version into the build command
# by hand is how a binary ends up claiming a release it does not match.
set -euo pipefail

# Resolve the repository root from this script, so it works from any directory and
# from paths containing spaces.
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

skip_web=0
out=""

usage() {
    sed -n '3,12p' "$0" | sed 's/^# \{0,1\}//'
}

while [ "$#" -gt 0 ]; do
    case "$1" in
        --skip-web) skip_web=1 ;;
        --out)
            shift
            if [ "$#" -eq 0 ]; then
                echo "build: --out needs a path" >&2
                exit 2
            fi
            out="$1"
            ;;
        -h | --help)
            usage
            exit 0
            ;;
        *)
            echo "build: unknown argument: $1 (try --help)" >&2
            exit 2
            ;;
    esac
    shift
done

if [ -z "$out" ]; then
    case "$(uname -s)" in
        MINGW* | MSYS* | CYGWIN*) out="larxy.exe" ;;
        *) out="larxy" ;;
    esac
fi

# Bash does not search the current directory for a bare command name, so a default of
# "larxy.exe" would build fine and then fail at the version banner below. A path
# without a separator is meant relative to the repository root.
case "$out" in
    */*) ;;
    *) out="./$out" ;;
esac

# Fall back rather than fail: a build without git (a tarball, a CI checkout with no
# tags) should still produce a working binary, and "dev" is the honest label for it.
version="$(git describe --tags --always --dirty 2>/dev/null || true)"
[ -n "$version" ] || version="dev"
commit="$(git rev-parse --short HEAD 2>/dev/null || true)"
[ -n "$commit" ] || commit="none"

if [ "$skip_web" -eq 0 ]; then
    if [ ! -d web/node_modules ]; then
        echo "build: web/node_modules is missing." >&2
        echo "build: run 'cd web && pnpm install' once, or pass --skip-web to build" >&2
        echo "build: the binary without the embedded dashboard." >&2
        exit 1
    fi
    # Git Bash does not honour PATHEXT, so a pnpm installed as a .cmd shim is not
    # found by the bare name there.
    pnpm_bin="$(command -v pnpm || command -v pnpm.cmd || true)"
    if [ -z "$pnpm_bin" ]; then
        echo "build: pnpm is not on PATH." >&2
        exit 1
    fi
    echo "==> frontend"
    ( cd web && "$pnpm_bin" build )
fi

echo "==> binary  version=$version commit=$commit"
go build -ldflags "-X main.version=$version -X main.commit=$commit" -o "$out" ./cmd/larxy

echo "==> $("$out" --version)"
