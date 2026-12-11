<#
.SYNOPSIS
  uninstall-apexcode.ps1 -- remove the ApexCode desktop app installed on Windows.

.DESCRIPTION
  Removes the ApexCode binary directory (only when marked with .apex-installed), Start Menu and
  Desktop shortcuts, and the HKCU Installed Apps registry entry. Safe to run twice. Leaves the
  apex CLI (~/.local/bin/apex.exe), T3 Code skills, and %AppData%\ApexCode user state intact
  unless -PurgeState is passed.

.PARAMETER InstallDir
  Installation directory. Default: $env:LOCALAPPDATA\Programs\ApexCode.

.PARAMETER StartMenuDir
  Override Start Menu Programs directory (mainly for isolated tests).

.PARAMETER DesktopDir
  Override Desktop directory (mainly for isolated tests).

.PARAMETER NoUninstallEntry
  Skip removing the HKCU Uninstall registry key (mainly for isolated tests).

.PARAMETER PurgeState
  Also delete %AppData%\ApexCode (workspaces, transcripts, managed harnesses, and accounts).
#>
[CmdletBinding()]
param(
  [string]$InstallDir,
  [string]$StartMenuDir,
  [string]$DesktopDir,
  [switch]$NoUninstallEntry,
  [switch]$PurgeState
)

$ErrorActionPreference = 'Stop'
$markName = '.apex-installed'

if (-not $InstallDir) {
  if ($env:LOCALAPPDATA) {
    $InstallDir = Join-Path (Join-Path $env:LOCALAPPDATA 'Programs') 'ApexCode'
  }
}
if (-not $StartMenuDir) {
  $StartMenuDir = [Environment]::GetFolderPath('Programs')
}
if (-not $DesktopDir) {
  $DesktopDir = [Environment]::GetFolderPath('Desktop')
}

$exeDest = if ($InstallDir) { Join-Path $InstallDir 'ApexCode.exe' } else { '' }

# Stop any running ApexCode instance from this install directory.
if ($exeDest) {
  Get-Process -Name 'ApexCode' -ErrorAction SilentlyContinue | ForEach-Object {
    try {
      if ($_.Path -and ($_.Path -ieq $exeDest)) {
        Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
        Start-Sleep -Milliseconds 300
      }
    } catch {}
  }
}

# Remove shortcuts.
if ($StartMenuDir) {
  Remove-Item -LiteralPath (Join-Path $StartMenuDir 'ApexCode.lnk') -Force -ErrorAction SilentlyContinue
}
if ($DesktopDir) {
  Remove-Item -LiteralPath (Join-Path $DesktopDir 'ApexCode.lnk') -Force -ErrorAction SilentlyContinue
}

# Remove HKCU Installed Apps entry.
if (-not $NoUninstallEntry.IsPresent) {
  $regKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApexCode'
  if (Test-Path -LiteralPath $regKey) {
    Remove-Item -LiteralPath $regKey -Recurse -Force -ErrorAction SilentlyContinue
  }
}

# Remove install dir only when owned by ApexCode (.apex-installed marker present).
if ($InstallDir -and (Test-Path -LiteralPath $InstallDir)) {
  $markPath = Join-Path $InstallDir $markName
  if (Test-Path -LiteralPath $markPath) {
    Remove-Item -LiteralPath $InstallDir -Recurse -Force -ErrorAction SilentlyContinue
  } else {
    Write-Warning "uninstall-apexcode: skipped $InstallDir (missing $markName marker)"
  }
}

if ($PurgeState.IsPresent -and $env:APPDATA) {
  $stateDir = Join-Path $env:APPDATA 'ApexCode'
  if (Test-Path -LiteralPath $stateDir) {
    Remove-Item -LiteralPath $stateDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}

Write-Host '[ok] ApexCode removed. (apex CLI and T3 Code skills were not modified)' -ForegroundColor Green
exit 0
