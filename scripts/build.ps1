<#
.SYNOPSIS
    Builds larxy with the version taken from the git tag instead of typed by hand.

.DESCRIPTION
    Develops the same way as scripts/build.sh: the frontend is built first (its output
    is embedded in the binary), then the Go binary, with the version and commit
    injected through -ldflags.

        .\scripts\build.ps1                  # frontend + binary
        .\scripts\build.ps1 -SkipWeb         # binary only (Go changes)
        .\scripts\build.ps1 -Out C:\tmp\larxy.exe

    The version comes from `git describe --tags --always --dirty`, so a binary built
    on a tagged commit reports the tag, one built between tags reports the commit, and
    one built on a dirty tree says so. Typing the version into the build command by
    hand is how a binary ends up claiming a release it does not match.

.PARAMETER SkipWeb
    Skip the frontend build. Only use this when nothing under web/ changed.

.PARAMETER Out
    Output path. Defaults to larxy.exe next to this repository root.
#>
[CmdletBinding()]
param(
    [switch]$SkipWeb,
    [string]$Out
)

$ErrorActionPreference = 'Stop'

# Reads a value from git, falling back when git is absent or the call fails. Wrapped
# because a non-zero exit from a native command is not always an error the caller can
# catch, and a build should not die because a repository has no tags yet.
function Get-GitValue {
    param(
        [string[]]$GitArgs,
        [string]$Fallback
    )
    try {
        $value = & git @GitArgs 2>$null
        if ($LASTEXITCODE -eq 0 -and $value) {
            return ($value | Select-Object -First 1).Trim()
        }
    } catch {
        # Fall through to the fallback below.
    }
    return $Fallback
}

$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    if (-not $Out) { $Out = 'larxy.exe' }
    # PowerShell does not search the current directory for a bare command name, so a
    # relative -Out would fail at the "print --version" step below. Resolve it once.
    if (-not [System.IO.Path]::IsPathRooted($Out)) {
        $Out = Join-Path (Get-Location).Path $Out
    }

    $version = Get-GitValue -GitArgs @('describe', '--tags', '--always', '--dirty') -Fallback 'dev'
    $commit = Get-GitValue -GitArgs @('rev-parse', '--short', 'HEAD') -Fallback 'none'

    if (-not $SkipWeb) {
        if (-not (Test-Path 'web/node_modules')) {
            throw "web/node_modules is missing. Run 'cd web; pnpm install' once, or pass -SkipWeb to build the binary without the embedded dashboard."
        }
        Write-Host '==> frontend'
        Push-Location web
        try {
            pnpm build
            if ($LASTEXITCODE -ne 0) { throw "pnpm build failed with exit code $LASTEXITCODE" }
        } finally {
            Pop-Location
        }
    }

    Write-Host "==> binary  version=$version commit=$commit"
    go build -ldflags "-X main.version=$version -X main.commit=$commit" -o $Out ./cmd/larxy
    if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }

    Write-Host ('==> ' + (& $Out --version))
} finally {
    Pop-Location
}
