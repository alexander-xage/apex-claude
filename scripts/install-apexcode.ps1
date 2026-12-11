<#
.SYNOPSIS
  install-apexcode.ps1 -- build and install the ApexCode desktop app on Windows.

.DESCRIPTION
  Installs ApexCode per-user into %LocalAppData%\Programs\ApexCode (no Administrator rights
  required), creates a Start Menu shortcut (and optional Desktop shortcut), and registers a
  per-user Windows Installed Apps uninstall entry. Leaves the apex CLI (~/.local/bin/apex.exe),
  ~/.config/apex/manifest, and all T3 Code / harness skills completely untouched.

  Runs on Windows PowerShell 5.1 and PowerShell 7+. Undo from Windows Settings -> Installed Apps
  or by running scripts/uninstall-apexcode.ps1.

.PARAMETER InstallDir
  Target installation directory. Default: $env:LOCALAPPDATA\Programs\ApexCode.

.PARAMETER Bin
  Install an existing apexcode.exe binary instead of building from source.

.PARAMETER SkipFrontend
  Skip `npm ci && npm run build` and reuse the existing app/frontend/dist bundle.

.PARAMETER DesktopShortcut
  Also create an ApexCode shortcut on the Desktop.

.PARAMETER Launch
  Launch ApexCode after installation completes.

.PARAMETER StartMenuDir
  Override Start Menu Programs directory (mainly for isolated tests).

.PARAMETER DesktopDir
  Override Desktop directory (mainly for isolated tests).

.PARAMETER NoUninstallEntry
  Skip writing the HKCU Uninstall registry key (mainly for isolated tests).
#>
[CmdletBinding()]
param(
  [string]$InstallDir,
  [string]$Bin,
  [switch]$SkipFrontend,
  [switch]$DesktopShortcut,
  [switch]$Launch,
  [string]$StartMenuDir,
  [string]$DesktopDir,
  [switch]$NoUninstallEntry
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$markName = '.apex-installed'

function Fail {
  param([int]$Code, [string]$Message)
  Write-Error "install-apexcode: $Message"
  exit $Code
}

function Warn {
  param([string]$Message)
  Write-Warning "install-apexcode: $Message"
}

if (-not $InstallDir) {
  if (-not $env:LOCALAPPDATA) { Fail 1 'LOCALAPPDATA is not set; pass -InstallDir' }
  $InstallDir = Join-Path (Join-Path $env:LOCALAPPDATA 'Programs') 'ApexCode'
}
if (-not $StartMenuDir) {
  $StartMenuDir = Join-Path ([Environment]::GetFolderPath('Programs')) ''
}
if (-not $DesktopDir) {
  $DesktopDir = [Environment]::GetFolderPath('Desktop')
}

$exeDest = Join-Path $InstallDir 'ApexCode.exe'
$iconSrc = Join-Path (Join-Path (Join-Path (Join-Path $repo 'app') 'build') 'windows') 'icon.ico'
$iconDest = Join-Path $InstallDir 'icon.ico'
$uninstallSrc = Join-Path $PSScriptRoot 'uninstall-apexcode.ps1'
$uninstallDest = Join-Path $InstallDir 'uninstall.ps1'
$markPath = Join-Path $InstallDir $markName

# Preflight checks.
if ($Bin) {
  if (-not (Test-Path -LiteralPath $Bin -PathType Leaf)) { Fail 1 "binary not found: $Bin" }
} else {
  if (-not (Get-Command go -ErrorAction SilentlyContinue)) { Fail 2 'go is required on PATH to build ApexCode (or pass -Bin)' }
  if (-not $SkipFrontend) {
    if (-not (Get-Command npm -ErrorAction SilentlyContinue)) { Fail 2 'npm is required on PATH to build the frontend (or pass -SkipFrontend / -Bin)' }
  }
}

# Check WebView2 runtime presence (advisory only).
$wv2Keys = @(
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
  'HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
  'HKCU:\Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
)
$hasWV2 = $false
foreach ($k in $wv2Keys) {
  if (Test-Path -LiteralPath $k) {
    $pv = (Get-ItemProperty -LiteralPath $k -Name pv -ErrorAction SilentlyContinue).pv
    if ($pv -and $pv -ne '0.0.0.0') { $hasWV2 = $true; break }
  }
}
if (-not $hasWV2) {
  Warn 'Microsoft Edge WebView2 Runtime was not detected; ApexCode requires it (https://developer.microsoft.com/microsoft-edge/webview2/).'
}

# Safety: do not clobber a non-empty directory that ApexCode did not install.
if ((Test-Path -LiteralPath $InstallDir) -and -not (Test-Path -LiteralPath $markPath)) {
  $existing = @(Get-ChildItem -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue)
  if ($existing.Count -gt 0) {
    Fail 1 "$InstallDir already exists and was not installed by ApexCode; choose another -InstallDir or clear it first"
  }
}

# Build frontend + Windows binary unless -Bin was supplied.
$srcBin = $Bin
if (-not $srcBin) {
  $frontendDir = Join-Path (Join-Path $repo 'app') 'frontend'
  $appDir = Join-Path $repo 'app'
  $outBin = Join-Path (Join-Path $repo 'bin') 'apexcode.exe'

  if (-not $SkipFrontend) {
    Write-Host '[1/3] Building ApexCode frontend...'
    Push-Location $frontendDir
    $ErrorActionPreference = 'Continue'
    try {
      if (Test-Path -LiteralPath (Join-Path $frontendDir 'package-lock.json')) {
        npm ci
      } else {
        npm install
      }
      if ($LASTEXITCODE -ne 0) { Fail 1 "npm install failed ($LASTEXITCODE)" }
      npm run build
      if ($LASTEXITCODE -ne 0) { Fail 1 "npm run build failed ($LASTEXITCODE)" }
    } finally {
      $ErrorActionPreference = 'Stop'
      Pop-Location
    }
  } else {
    Write-Host '[1/3] Skipping frontend build (-SkipFrontend)...'
  }

  Write-Host '[2/3] Building ApexCode Windows binary...'
  New-Item -ItemType Directory -Force -Path (Split-Path $outBin -Parent) | Out-Null
  Push-Location $appDir
  $ErrorActionPreference = 'Continue'
  $oldCgo = $env:CGO_ENABLED
  $oldGowork = $env:GOWORK
  $env:CGO_ENABLED = '0'
  $env:GOWORK = ''
  try {
    go build -tags production -trimpath -ldflags='-w -s -H windowsgui' -o $outBin .
    $rc = $LASTEXITCODE
  } finally {
    $env:CGO_ENABLED = $oldCgo
    $env:GOWORK = $oldGowork
    $ErrorActionPreference = 'Stop'
    Pop-Location
  }
  if ($rc -ne 0) { Fail 1 "go build failed ($rc)" }
  $srcBin = $outBin
}

# Stop any running ApexCode process rooted in InstallDir before overwriting.
Get-Process -Name 'ApexCode' -ErrorAction SilentlyContinue | ForEach-Object {
  try {
    if ($_.Path -and ($_.Path -ieq $exeDest)) {
      Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
      Start-Sleep -Milliseconds 300
    }
  } catch {}
}

Write-Host "[3/3] Installing ApexCode to $InstallDir..."
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Copy-Item -LiteralPath $srcBin -Destination $exeDest -Force
if (Test-Path -LiteralPath $iconSrc -PathType Leaf) {
  Copy-Item -LiteralPath $iconSrc -Destination $iconDest -Force
}
if (Test-Path -LiteralPath $uninstallSrc -PathType Leaf) {
  Copy-Item -LiteralPath $uninstallSrc -Destination $uninstallDest -Force
}
[IO.File]::WriteAllBytes($markPath, (New-Object byte[] 0))

# Helper to create Windows .lnk shortcuts.
function New-Shortcut {
  param([string]$ShortcutPath, [string]$TargetPath, [string]$IconPath, [string]$Description)
  New-Item -ItemType Directory -Force -Path (Split-Path $ShortcutPath -Parent) | Out-Null
  $wsh = New-Object -ComObject WScript.Shell
  $sc = $wsh.CreateShortcut($ShortcutPath)
  $sc.TargetPath = $TargetPath
  $sc.WorkingDirectory = $env:USERPROFILE
  $sc.Description = $Description
  if ($IconPath -and (Test-Path -LiteralPath $IconPath -PathType Leaf)) {
    $sc.IconLocation = "$IconPath,0"
  }
  $sc.Save()
}

$startLink = Join-Path $StartMenuDir 'ApexCode.lnk'
New-Shortcut -ShortcutPath $startLink -TargetPath $exeDest -IconPath $iconDest -Description 'ApexCode -- Native desktop shell for Apex'

$desktopLink = ''
if ($DesktopShortcut.IsPresent -and $DesktopDir) {
  $desktopLink = Join-Path $DesktopDir 'ApexCode.lnk'
  New-Shortcut -ShortcutPath $desktopLink -TargetPath $exeDest -IconPath $iconDest -Description 'ApexCode -- Native desktop shell for Apex'
}

if (-not $NoUninstallEntry.IsPresent) {
  $version = '0.4.0'
  $infoPath = Join-Path (Join-Path (Join-Path (Join-Path $repo 'app') 'build') 'windows') 'info.json'
  if (Test-Path -LiteralPath $infoPath -PathType Leaf) {
    try {
      $info = Get-Content -LiteralPath $infoPath -Raw | ConvertFrom-Json
      if ($info.fixed.file_version) { $version = [string]$info.fixed.file_version }
    } catch {}
  }
  $regKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApexCode'
  New-Item -Path $regKey -Force | Out-Null
  $sizeKB = [int][Math]::Ceiling(((Get-Item -LiteralPath $exeDest).Length) / 1024)
  $uninstallCmd = "powershell.exe -NoProfile -ExecutionPolicy Bypass -File `"$uninstallDest`" -InstallDir `"$InstallDir`""
  Set-ItemProperty -Path $regKey -Name 'DisplayName' -Value 'ApexCode'
  Set-ItemProperty -Path $regKey -Name 'DisplayVersion' -Value $version
  Set-ItemProperty -Path $regKey -Name 'Publisher' -Value 'Apex'
  Set-ItemProperty -Path $regKey -Name 'InstallLocation' -Value $InstallDir
  if (Test-Path -LiteralPath $iconDest -PathType Leaf) {
    Set-ItemProperty -Path $regKey -Name 'DisplayIcon' -Value $iconDest
  } else {
    Set-ItemProperty -Path $regKey -Name 'DisplayIcon' -Value $exeDest
  }
  Set-ItemProperty -Path $regKey -Name 'UninstallString' -Value $uninstallCmd
  Set-ItemProperty -Path $regKey -Name 'EstimatedSize' -Type DWord -Value $sizeKB
  Set-ItemProperty -Path $regKey -Name 'NoModify' -Type DWord -Value 1
  Set-ItemProperty -Path $regKey -Name 'NoRepair' -Type DWord -Value 1
}

Write-Host "[ok] ApexCode installed -> $exeDest" -ForegroundColor Green
Write-Host "     Start Menu: $startLink"
if ($desktopLink) { Write-Host "     Desktop:    $desktopLink" }
Write-Host '     (apex CLI and T3 Code skills were not modified)'

if ($Launch.IsPresent) {
  Start-Process -FilePath $exeDest -WorkingDirectory $env:USERPROFILE | Out-Null
}
exit 0
