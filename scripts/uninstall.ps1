<#
.SYNOPSIS
  Cleanly uninstall GeminiIris Desktop Pet & Antigravity plugin (optionally keeping user preferences).
#>
param(
  [string]$InstallDir = "",
  [switch]$RemovePrefs
)

$ErrorActionPreference = "Stop"

if (-not $InstallDir) {
  $InstallDir = Join-Path $env:USERPROFILE ".gemini\config\plugins\iris-companion"
}

Get-Process -Name "iris-pet" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 300

if (Test-Path $InstallDir) {
  Remove-Item -Path $InstallDir -Recurse -Force
  Write-Host "[OK] Removed plugin directory: $InstallDir" -ForegroundColor Green
} else {
  Write-Host "Plugin directory not found: $InstallDir" -ForegroundColor Yellow
}

if ($RemovePrefs) {
  $DataDir = Join-Path $env:USERPROFILE ".gemini\antigravity\plugin_data\iris-companion"
  if (Test-Path $DataDir) {
    Remove-Item -Path $DataDir -Recurse -Force
    Write-Host "[OK] Removed user preferences: $DataDir" -ForegroundColor Green
  }
} else {
  Write-Host "User preferences (pet_prefs.json) were preserved. Pass -RemovePrefs to delete them too." -ForegroundColor Gray
}
