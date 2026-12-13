<#
.SYNOPSIS
  Build and package a self-contained portable Windows Release zip + SHA256SUMS.txt.
#>
param(
  [string]$Version = "1.0.0",
  [string]$GoExe = ""
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot

# 1. Build & test both pure-Go executables
& (Join-Path $PSScriptRoot "build.ps1") -GoExe $GoExe

# 2. Stage portable release tree
$DistDir = Join-Path $RepoRoot "dist"
$BundleName = "GeminiIris-v$Version-windows-amd64"
$StageRoot = Join-Path $DistDir $BundleName
$StagePlugin = Join-Path $StageRoot "iris-companion"
$ZipPath = Join-Path $DistDir "$BundleName.zip"
$SumPath = Join-Path $DistDir "SHA256SUMS.txt"

if (Test-Path $StageRoot) { Remove-Item -Path $StageRoot -Recurse -Force }
if (Test-Path $ZipPath) { Remove-Item -Path $ZipPath -Force }
New-Item -ItemType Directory -Force -Path "$StagePlugin\bin", "$StagePlugin\assets\video", "$StagePlugin\assets\anchors", "$StagePlugin\assets\audio" | Out-Null

# Top-level installer scripts & docs inside the zip
Copy-Item (Join-Path $RepoRoot "scripts\install.ps1")   (Join-Path $StageRoot "install.ps1") -Force
Copy-Item (Join-Path $RepoRoot "scripts\uninstall.ps1") (Join-Path $StageRoot "uninstall.ps1") -Force
Copy-Item (Join-Path $RepoRoot "README.md")             (Join-Path $StageRoot "README.md") -Force
Copy-Item (Join-Path $RepoRoot "LICENSE")               (Join-Path $StageRoot "LICENSE") -Force

# Self-contained Antigravity plugin + standalone pet folder
foreach ($f in @("plugin.json", "mcp_config.json", "hooks.json", "README.md")) {
  Copy-Item (Join-Path $RepoRoot $f) (Join-Path $StagePlugin $f) -Force
}
Copy-Item (Join-Path $RepoRoot "bin\iris-companion.exe") (Join-Path $StagePlugin "bin\iris-companion.exe") -Force
Copy-Item (Join-Path $RepoRoot "bin\iris-pet.exe")       (Join-Path $StagePlugin "bin\iris-pet.exe") -Force
Copy-Item (Join-Path $RepoRoot "assets\logo.jpg")        (Join-Path $StagePlugin "assets\logo.jpg") -Force
Copy-Item (Join-Path $RepoRoot "assets\companion.html")  (Join-Path $StagePlugin "assets\companion.html") -Force
Copy-Item (Join-Path $RepoRoot "assets\video\green_*.mp4")          (Join-Path $StagePlugin "assets\video\") -Force
# Only P_Green_Idle.jpg is needed at runtime (1-frame fallback); other anchors are source keyframes only.
Copy-Item (Join-Path $RepoRoot "assets\anchors\P_Green_Idle.jpg")   (Join-Path $StagePlugin "assets\anchors\") -Force
Copy-Item (Join-Path $RepoRoot "assets\audio\*.wav")                (Join-Path $StagePlugin "assets\audio\") -Force

Write-Host "Compressing $ZipPath ..." -ForegroundColor Cyan
Compress-Archive -Path $StageRoot -DestinationPath $ZipPath -CompressionLevel Optimal

$Hash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
"$Hash  $BundleName.zip" | Set-Content -Path $SumPath -Encoding ascii

$Item = Get-Item $ZipPath
Write-Host ""
Write-Host ("[OK] Release archive ready: {0} ({1:N2} MB)" -f $Item.FullName, ($Item.Length / 1MB)) -ForegroundColor Green
Write-Host ("[OK] SHA-256: {0}" -f $Hash) -ForegroundColor Green
