<#
.SYNOPSIS
  Build GeminiIris (iris-companion.exe + iris-pet.exe) as pure-Go Windows executables (CGO_ENABLED=0).
#>
param(
  [string]$GoExe = ""
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot

if (-not $GoExe) {
  $cmd = Get-Command go -ErrorAction SilentlyContinue
  if ($cmd) {
    $GoExe = $cmd.Source
  } else {
    throw "Go toolchain not found in PATH. Pass -GoExe <path-to-go.exe> or install Go 1.24+."
  }
}

$env:CGO_ENABLED = "0"
$BinDir = Join-Path $RepoRoot "bin"
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

Write-Host "[1/4] Testing & building iris-companion.exe..." -ForegroundColor Cyan
Push-Location (Join-Path $RepoRoot "src")
try {
  & $GoExe vet .
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  & $GoExe test -v .
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  & $GoExe build -trimpath -ldflags="-s -w" -o (Join-Path $BinDir "iris-companion.exe") .
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
  Pop-Location
}

Write-Host "[2/4] Testing & building iris-pet.exe (pure-Go native Win32/MediaFoundation engine)..." -ForegroundColor Cyan
Push-Location (Join-Path $RepoRoot "src\pet")
try {
  & $GoExe vet ./...
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  & $GoExe test -v ./...
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  & $GoExe build -trimpath -ldflags="-H windowsgui -s -w" -o (Join-Path $BinDir "iris-pet.exe") .
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
  Pop-Location
}

Write-Host "[3/4] Build outputs:" -ForegroundColor Green
Get-Item (Join-Path $BinDir "iris-companion.exe"), (Join-Path $BinDir "iris-pet.exe") |
  Select-Object Name, Length, LastWriteTime | Format-Table -AutoSize
