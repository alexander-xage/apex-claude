<#
.SYNOPSIS
  uninstall-apexcode.ps1 -- remove the ApexCode (Active or Canary) desktop app installed on Windows.

.DESCRIPTION
  Stops any running ApexCode / apexcode-helper processes rooted inside the installation directory,
  removes the binary directory (only when marked with .apex-installed), removes Start Menu and
  Desktop shortcuts, and deletes the HKCU Installed Apps registry entry. Safe to run twice.
  Leaves the apex CLI (~/.local/bin/apex.exe), T3 Code skills, and user state
  (%AppData%\ApexCode or %AppData%\ApexCode Canary) intact unless -PurgeState is passed.

.PARAMETER Channel
  Release channel to uninstall: 'active' (default, ApexCode) or 'canary' (ApexCode Canary).

.PARAMETER InstallDir
  Installation directory.
  Default: $env:LOCALAPPDATA\Programs\ApexCode (active) or $env:LOCALAPPDATA\Programs\ApexCode Canary (canary).

.PARAMETER StartMenuDir
  Override Start Menu Programs directory (mainly for isolated tests).

.PARAMETER DesktopDir
  Override Desktop directory (mainly for isolated tests).

.PARAMETER NoUninstallEntry
  Skip removing the HKCU Uninstall registry key (mainly for isolated tests).

.PARAMETER PurgeState
  Also delete %AppData%\ApexCode (active) or %AppData%\ApexCode Canary (canary) user state
  (workspaces, transcripts, managed harnesses, and accounts).
#>
[CmdletBinding()]
param(
  [ValidateSet('active', 'canary')]
  [string]$Channel = 'active',
  [string]$InstallDir,
  [string]$StartMenuDir,
  [string]$DesktopDir,
  [switch]$NoUninstallEntry,
  [switch]$PurgeState
)

$ErrorActionPreference = 'Stop'
$markName = '.apex-installed'

function Resolve-FullPath {
  param([string]$Path)
  if ([IO.Path]::IsPathRooted($Path)) {
    return [IO.Path]::GetFullPath($Path).TrimEnd('\', '/')
  }
  return [IO.Path]::GetFullPath((Join-Path (Get-Location).Path $Path)).TrimEnd('\', '/')
}

function Stop-ProcessesInDir {
  param([string]$Dir)
  if (-not $Dir -or -not (Test-Path -LiteralPath $Dir -PathType Container)) { return }
  $prefix = ([IO.Path]::GetFullPath($Dir)).TrimEnd('\', '/') + '\'
  $stoppedIds = New-Object System.Collections.ArrayList

  foreach ($proc in @(Get-Process -ErrorAction SilentlyContinue)) {
    if ($proc.Id -eq $PID) { continue }
    $procPath = $null
    try {
      $procPath = $proc.Path
    } catch {
      continue
    }
    if (-not $procPath) { continue }
    if ($procPath.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
      try {
        Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        [void]$stoppedIds.Add($proc.Id)
      } catch {}
    }
  }

  if ($stoppedIds.Count -gt 0) {
    $deadline = [DateTime]::UtcNow.AddSeconds(5)
    while ([DateTime]::UtcNow -lt $deadline) {
      $stillRunning = $false
      foreach ($procId in $stoppedIds) {
        if (Get-Process -Id $procId -ErrorAction SilentlyContinue) {
          $stillRunning = $true
          break
        }
      }
      if (-not $stillRunning) { break }
      Start-Sleep -Milliseconds 150
    }
    Start-Sleep -Milliseconds 250
  }
}

if ($Channel -eq 'canary') {
  $appName = 'ApexCode Canary'
  $shortcutName = 'ApexCode Canary.lnk'
  $regKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApexCodeCanary'
  $stateLeaf = 'ApexCode Canary'
} else {
  $appName = 'ApexCode'
  $shortcutName = 'ApexCode.lnk'
  $regKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApexCode'
  $stateLeaf = 'ApexCode'
}

if (-not $InstallDir) {
  if ($env:LOCALAPPDATA) {
    $InstallDir = Join-Path (Join-Path $env:LOCALAPPDATA 'Programs') $appName
  }
}
if ($InstallDir) {
  $InstallDir = Resolve-FullPath $InstallDir
}
if (-not $StartMenuDir) {
  $StartMenuDir = [Environment]::GetFolderPath('Programs')
}
if (-not $DesktopDir) {
  $DesktopDir = [Environment]::GetFolderPath('Desktop')
}

# Stop any running processes rooted inside InstallDir (main exe, apexcode-helper.exe, etc.).
if ($InstallDir) {
  Stop-ProcessesInDir -Dir $InstallDir
}

# Remove shortcuts.
if ($StartMenuDir) {
  Remove-Item -LiteralPath (Join-Path $StartMenuDir $shortcutName) -Force -ErrorAction SilentlyContinue
}
if ($DesktopDir) {
  Remove-Item -LiteralPath (Join-Path $DesktopDir $shortcutName) -Force -ErrorAction SilentlyContinue
}

# Remove HKCU Installed Apps entry.
if (-not $NoUninstallEntry.IsPresent) {
  if (Test-Path -LiteralPath $regKey) {
    Remove-Item -LiteralPath $regKey -Recurse -Force -ErrorAction SilentlyContinue
  }
}

# Remove install dir only when owned by ApexCode (.apex-installed marker present).
if ($InstallDir -and (Test-Path -LiteralPath $InstallDir)) {
  $markPath = Join-Path $InstallDir $markName
  if (Test-Path -LiteralPath $markPath) {
    # Step out of InstallDir if it is our current working directory so removal succeeds cleanly.
    $cwdFull = ([IO.Path]::GetFullPath((Get-Location).Path)).TrimEnd('\', '/')
    if (($cwdFull -ieq $InstallDir) -or $cwdFull.StartsWith(($InstallDir + '\'), [StringComparison]::OrdinalIgnoreCase)) {
      Set-Location ([IO.Path]::GetTempPath())
    }
    Remove-Item -LiteralPath $InstallDir -Recurse -Force -ErrorAction SilentlyContinue
  } else {
    Write-Warning "uninstall-apexcode: skipped $InstallDir (missing $markName marker)"
  }
}

if ($PurgeState.IsPresent -and $env:APPDATA) {
  $stateDir = Join-Path $env:APPDATA $stateLeaf
  if (Test-Path -LiteralPath $stateDir) {
    Remove-Item -LiteralPath $stateDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}

Write-Host "[ok] $appName removed. (apex CLI and T3 Code skills were not modified)" -ForegroundColor Green
exit 0
