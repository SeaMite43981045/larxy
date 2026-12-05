#!/usr/bin/env bash
#
# Builds the release artifacts into dist/, ready to attach to a GitHub release.
#
#   ./scripts/release.sh
#
# Cross-compiles every target from one machine: the binary is CGO-free by design
# (modernc.org/sqlite), so no target needs a matching build host. The version and
# commit come from scripts/build.sh, which is called once per target, so the tag
# derivation and the ldflags live in exactly one place.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

outdir="dist"

# The targets shipped in a release. Adding a platform is one line here; the rest of
# the script does not care.
targets="windows/amd64 linux/amd64 linux/arm64"

version="$(git describe --tags --always --dirty 2>/dev/null || true)"
[ -n "$version" ] || version="dev"

if [ ! -d web/node_modules ]; then
    echo "release: web/node_modules is missing." >&2
    echo "release: run 'cd web && pnpm install' first." >&2
    exit 1
fi

# ---- packaging helpers ----------------------------------------------------------
#
# `zip` is not present everywhere (Git Bash on Windows ships no zip), so fall back to
# the bsdtar that Windows itself provides, which can write zip archives. A missing
# packer is a hard error rather than a silently different artifact format.
make_zip() {
    # $1 = archive path, $2 = directory to pack, run from the parent directory
    if command -v zip >/dev/null 2>&1; then
        zip -qr "$1" "$2"
    elif tar --format=zip -cf "$1" "$2" 2>/dev/null; then
        :
    else
        echo "release: neither zip nor 'tar --format=zip' is available" >&2
        return 1
    fi
}

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$@"
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$@"
    else
        echo "release: no sha256sum or shasum on PATH" >&2
        return 1
    fi
}

# ---- build ----------------------------------------------------------------------

# A stale artifact from a previous version must never be uploaded alongside the new
# one, so the directory is rebuilt from scratch every time.
rm -rf "$outdir"
mkdir -p "$outdir/staging"

echo "==> frontend"
( cd web && pnpm build )

for target in $targets; do
    goos="${target%%/*}"
    goarch="${target##*/}"
    name="larxy_${version}_${goos}_${goarch}"

    if [ "$goos" = "windows" ]; then
        bin="larxy.exe"
    else
        bin="larxy"
    fi

    stage="$outdir/staging/$name"
    mkdir -p "$stage"

    echo "==> $target"
    GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 \
        ./scripts/build.sh --skip-web --out "$stage/$bin" >/dev/null

    # Shipped alongside the binary so a downloaded archive is usable on its own.
    cp README.md LICENSE "$stage/"

    if [ "$goos" = "windows" ]; then
        ( cd "$outdir/staging" && make_zip "../$name.zip" "$name" )
        artifact="$name.zip"
    else
        tar -czf "$outdir/$name.tar.gz" -C "$outdir/staging" "$name"
        artifact="$name.tar.gz"
    fi

    echo "    $outdir/$artifact"
done

rm -rf "$outdir/staging"

# ---- checksums ------------------------------------------------------------------

( cd "$outdir" && sha256_of ./*.zip ./*.tar.gz >SHA256SUMS )

echo
echo "==> artifacts"
( cd "$outdir" && ls -lh ./*.zip ./*.tar.gz SHA256SUMS | awk '{printf "    %-8s %s\n", $5, $9}' )
echo
echo "    version $version"
echo "    verify with: (cd $outdir && sha256sum -c SHA256SUMS)"
