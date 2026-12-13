param(
  [string]$Repo = "WittyRyuji/GeminiIris",
  [string]$Tag = "latest",
  [string]$InstallDir = "",
  [switch]$NoLaunch
)

# GeminiIris Desktop Pet & Antigravity Companion One-Click Installer (Windows 10/11 x64).
# Modes:
#   1. Remote one-liner:  irm https://raw.githubusercontent.com/WittyRyuji/GeminiIris/main/scripts/install.ps1 | iex
#   2. Portable release:  .\install.ps1  (next to iris-companion\ inside extracted release zip)
#   3. Git repo source:   .\scripts\install.ps1

$ErrorActionPreference = "Stop"

try {
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
} catch {
  # Ignore on PowerShell 7+ / systems where TLS 1.2+ is already enforced.
}

if (-not $InstallDir) {
  $InstallDir = Join-Path $env:USERPROFILE ".gemini\config\plugins\iris-companion"
}

function Stop-IrisProcesses {
  Get-Process -Name "iris-pet" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
  Start-Sleep -Milliseconds 300
}

function Copy-PluginTree([string]$SourcePluginDir, [string]$TargetDir) {
  New-Item -ItemType Directory -Force -Path $TargetDir | Out-Null
  New-Item -ItemType Directory -Force -Path (Join-Path $TargetDir "bin") | Out-Null

  foreach ($f in @("plugin.json", "mcp_config.json", "hooks.json", "README.md")) {
    $srcFile = Join-Path $SourcePluginDir $f
    if (Test-Path $srcFile) {
      Copy-Item -Path $srcFile -Destination (Join-Path $TargetDir $f) -Force
    }
  }

  $srcAssets = Join-Path $SourcePluginDir "assets"
  if (Test-Path $srcAssets) {
    Copy-Item -Path $srcAssets -Destination $TargetDir -Recurse -Force
  }

  $srcPet = Join-Path $SourcePluginDir "bin\iris-pet.exe"
  if (-not (Test-Path $srcPet)) {
    throw "Missing binary: $srcPet"
  }
  Copy-Item -Path $srcPet -Destination (Join-Path $TargetDir "bin\iris-pet.exe") -Force

  $srcComp = Join-Path $SourcePluginDir "bin\iris-companion.exe"
  $dstComp = Join-Path $TargetDir "bin\iris-companion.exe"
  if (-not (Test-Path $srcComp)) {
    throw "Missing binary: $srcComp"
  }
  try {
    Copy-Item -Path $srcComp -Destination $dstComp -Force -ErrorAction Stop
  } catch {
    $bak = "$dstComp.bak.$(Get-Date -Format 'yyyyMMddHHmmss')"
    if (Test-Path $dstComp) {
      Move-Item -Path $dstComp -Destination $bak -Force
    }
    Copy-Item -Path $srcComp -Destination $dstComp -Force
    Write-Host "  (Previous iris-companion.exe was in use; swapped cleanly. Restart Antigravity to reload MCP.)" -ForegroundColor Yellow
  }
}

Write-Host ""
Write-Host "=============================================" -ForegroundColor Magenta
Write-Host "   GeminiIris Desktop Pet & AGY Installer" -ForegroundColor Cyan
Write-Host "=============================================" -ForegroundColor Magenta
Write-Host "Target plugin dir: $InstallDir" -ForegroundColor Gray

$LocalSource = ""
if ($PSScriptRoot) {
  $PortableSibling = Join-Path $PSScriptRoot "iris-companion"
  $RepoParent = Split-Path -Parent $PSScriptRoot
  if (Test-Path (Join-Path $PortableSibling "bin\iris-pet.exe")) {
    $LocalSource = $PortableSibling
  } elseif (Test-Path (Join-Path $RepoParent "plugin.json")) {
    if (-not (Test-Path (Join-Path $RepoParent "bin\iris-pet.exe"))) {
      $BuildScript = Join-Path $PSScriptRoot "build.ps1"
      if (Test-Path $BuildScript) {
        Write-Host "Building binaries from source..." -ForegroundColor Cyan
        & $BuildScript
      }
    }
    if (Test-Path (Join-Path $RepoParent "bin\iris-pet.exe")) {
      $LocalSource = $RepoParent
    }
  }
}

$TempDir = ""
$prevProgress = $ProgressPreference
try {
  if ($LocalSource) {
    Write-Host "Installing from local bundle: $LocalSource" -ForegroundColor Cyan
    Stop-IrisProcesses
    Copy-PluginTree -SourcePluginDir $LocalSource -TargetDir $InstallDir
  } else {
    Write-Host "Fetching release metadata from github.com/$Repo ($Tag)..." -ForegroundColor Cyan
    $ApiUrl = if ($Tag -eq "latest") {
      "https://api.github.com/repos/$Repo/releases/latest"
    } else {
      "https://api.github.com/repos/$Repo/releases/tags/$Tag"
    }
    $Headers = @{ "User-Agent" = "GeminiIris-Installer" }
    $Release = Invoke-RestMethod -Uri $ApiUrl -Headers $Headers
    $ZipAsset = $Release.assets | Where-Object { $_.name -like "*windows-amd64.zip" } | Select-Object -First 1
    if (-not $ZipAsset) {
      throw "No *windows-amd64.zip asset found in release $($Release.tag_name)."
    }

    $TempDir = Join-Path $env:TEMP ("GeminiIris_install_" + [Guid]::NewGuid().ToString("N").Substring(0, 8))
    New-Item -ItemType Directory -Force -Path $TempDir | Out-Null
    $ZipPath = Join-Path $TempDir $ZipAsset.name

    Write-Host ("Downloading {0} ({1:N1} MB)..." -f $ZipAsset.name, ($ZipAsset.size / 1MB)) -ForegroundColor Cyan
    $ProgressPreference = "SilentlyContinue"
    Invoke-WebRequest -UseBasicParsing -Uri $ZipAsset.browser_download_url -OutFile $ZipPath -Headers $Headers

    $SumAsset = $Release.assets | Where-Object { $_.name -eq "SHA256SUMS.txt" } | Select-Object -First 1
    if ($SumAsset) {
      $SumResp = Invoke-WebRequest -UseBasicParsing -Uri $SumAsset.browser_download_url -Headers $Headers
      $SumText = if ($SumResp.Content -is [byte[]]) {
        [System.Text.Encoding]::UTF8.GetString($SumResp.Content)
      } else {
        [string]$SumResp.Content
      }
      $ExpectedLine = ($SumText -split "`r?`n") | Where-Object { $_ -match [Regex]::Escape($ZipAsset.name) } | Select-Object -First 1
      if ($ExpectedLine) {
        $ExpectedHash = ($ExpectedLine.Trim() -split "\s+")[0].ToUpperInvariant()
        $ActualHash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToUpperInvariant()
        if ($ActualHash -ne $ExpectedHash) {
          throw "SHA-256 checksum mismatch! Expected $ExpectedHash, got $ActualHash."
        }
        Write-Host "SHA-256 checksum verified: $ActualHash" -ForegroundColor Green
      }
    }

    Write-Host "Extracting portable bundle..." -ForegroundColor Cyan
    $ExtractDir = Join-Path $TempDir "extracted"
    Expand-Archive -Path $ZipPath -DestinationPath $ExtractDir -Force

    $FoundPlugin = Get-ChildItem -Path $ExtractDir -Filter "plugin.json" -Recurse | Select-Object -First 1
    if (-not $FoundPlugin) {
      throw "Extracted archive does not contain plugin.json."
    }

    Stop-IrisProcesses
    Copy-PluginTree -SourcePluginDir $FoundPlugin.Directory.FullName -TargetDir $InstallDir
  }

  Write-Host ""
  Write-Host "[OK] GeminiIris installed cleanly to:" -ForegroundColor Green
  Write-Host "     $InstallDir" -ForegroundColor White
  Write-Host ""
  Write-Host "Next steps:" -ForegroundColor Cyan
  Write-Host "  1. Restart Antigravity (or refresh Plugins Manager) to enable MCP & lifecycle hooks."
  Write-Host "  2. Standalone / manual launch anytime:"
  Write-Host "     `"$InstallDir\bin\iris-pet.exe`"" -ForegroundColor Yellow
  Write-Host "  3. Right-click Iris -> Settings to customize %Self% / %User% names & idle frequency."
  Write-Host ""

  if (-not $NoLaunch) {
    $PetExe = Join-Path $InstallDir "bin\iris-pet.exe"
    Write-Host "Launching Iris Desktop Pet..." -ForegroundColor Green
    Start-Process -FilePath $PetExe -ArgumentList "--plugin_root=`"$InstallDir`""
  }
} finally {
  $ProgressPreference = $prevProgress
  if ($TempDir -and (Test-Path $TempDir)) {
    Remove-Item -Path $TempDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}
