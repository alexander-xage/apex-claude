<#
.SYNOPSIS
  install-apexcode.ps1 -- build and install the ApexCode (Active or Canary) CEF desktop app on Windows.

.DESCRIPTION
  Installs ApexCode per-user into %LocalAppData%\Programs\ApexCode (or ApexCode Canary for
  -Channel canary) with no Administrator rights required, creates a Start Menu shortcut (and
  optional Desktop shortcut), and registers a per-user Windows Installed Apps uninstall entry.
  Leaves the apex CLI (~/.local/bin/apex.exe), ~/.config/apex/manifest, and all T3 Code / harness
  skills completely untouched.

  Runs on Windows PowerShell 5.1 and PowerShell 7+. Undo from Windows Settings -> Installed Apps
  or by running scripts/uninstall-apexcode.ps1.

.PARAMETER Channel
  Release channel to install: 'active' (default, ApexCode) or 'canary' (ApexCode Canary).

.PARAMETER InstallDir
  Target installation directory.
  Default: $env:LOCALAPPDATA\Programs\ApexCode (active) or $env:LOCALAPPDATA\Programs\ApexCode Canary (canary).

.PARAMETER BundleDir
  Install all runtime files from an already-assembled Windows CEF bundle directory (for example
  the output of scripts/build-apexcode-windows.ps1 or an extracted release zip).

.PARAMETER Bin
  Install an existing ApexCode executable instead of building from source. When CEF runtime
  siblings (apexcode-cef.dll, apexcode-helper.exe, libcef.dll, locales\, helpers\, etc.) live
  alongside -Bin, they are copied too.

.PARAMETER CefDir
  Path to an extracted CEF 156 minimal Windows SDK directory passed through to
  scripts/build-apexcode-windows.ps1 when building from source.

.PARAMETER SkipFrontend
  Skip `npm ci && npm run build` and reuse the existing app/frontend/dist bundle.

.PARAMETER SkipHelpers
  Skip cross-compiling the bundled apex-remote helpers when building from source.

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
  [ValidateSet('active', 'canary')]
  [string]$Channel = 'active',
  [string]$InstallDir,
  [string]$BundleDir,
  [string]$Bin,
  [string]$CefDir,
  [switch]$SkipFrontend,
  [switch]$SkipHelpers,
  [switch]$DesktopShortcut,
  [switch]$Launch,
  [switch]$HotSwap,
  [string]$StartMenuDir,
  [string]$DesktopDir,
  [switch]$NoUninstallEntry
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$markName = '.apex-installed'

function Fail {
  param([int]$Code, [string]$Message)
  [Console]::Error.WriteLine("install-apexcode: error: $Message")
  exit $Code
}

function Resolve-FullPath {
  param([string]$Path)
  if ([IO.Path]::IsPathRooted($Path)) {
    return [IO.Path]::GetFullPath($Path).TrimEnd('\', '/')
  }
  return [IO.Path]::GetFullPath((Join-Path (Get-Location).Path $Path)).TrimEnd('\', '/')
}

function Copy-DirectoryContents {
  param([string]$SourceDir, [string]$DestDir)
  New-Item -ItemType Directory -Force -Path $DestDir | Out-Null
  foreach ($entry in @(Get-ChildItem -LiteralPath $SourceDir -Force)) {
    $target = Join-Path $DestDir $entry.Name
    if ($entry.PSIsContainer) {
      Copy-DirectoryContents -SourceDir $entry.FullName -DestDir $target
    } else {
      Copy-Item -LiteralPath $entry.FullName -Destination $target -Force
    }
  }
}

function Test-DirHasAncestorProcess {
  param([string]$Dir)
  if (-not $Dir -or -not (Test-Path -LiteralPath $Dir -PathType Container)) { return $false }
  $prefix = ([IO.Path]::GetFullPath($Dir)).TrimEnd('\', '/') + '\'
  try {
    $procs = Get-CimInstance Win32_Process -Property ProcessId, ParentProcessId, ExecutablePath -ErrorAction Stop
  } catch {
    return $false
  }
  $byId = @{}
  foreach ($p in $procs) {
    $byId[[int]$p.ProcessId] = $p
  }
  $curId = [int]$PID
  for ($hop = 0; $hop -lt 32; $hop++) {
    if (-not $byId.ContainsKey($curId)) { break }
    $entry = $byId[$curId]
    if ($entry.ExecutablePath -and $entry.ExecutablePath.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
      return $true
    }
    $nextId = [int]$entry.ParentProcessId
    if ($nextId -le 0 -or $nextId -eq $curId) { break }
    $curId = $nextId
  }
  return $false
}

function Move-TreeFilesToArchive {
  param([string]$SourceDir, [string]$ArchiveDir, [string]$SkipPrefix = '.hot-old-')
  New-Item -ItemType Directory -Force -Path $ArchiveDir | Out-Null
  foreach ($entry in @(Get-ChildItem -LiteralPath $SourceDir -Force -ErrorAction SilentlyContinue)) {
    if ($SkipPrefix -and $entry.Name.StartsWith($SkipPrefix, [StringComparison]::OrdinalIgnoreCase)) {
      continue
    }
    $dest = Join-Path $ArchiveDir $entry.Name
    if ($entry.PSIsContainer) {
      # Move files recursively rather than moving the directory handle itself, because Windows
      # rejects directory renames when a running process holds an open file inside that directory.
      Move-TreeFilesToArchive -SourceDir $entry.FullName -ArchiveDir $dest -SkipPrefix ''
    } else {
      Move-Item -LiteralPath $entry.FullName -Destination $dest -Force
    }
  }
}

function Remove-StaleHotOldDirs {
  param([string]$Dir)
  if (-not $Dir -or -not (Test-Path -LiteralPath $Dir -PathType Container)) { return }
  foreach ($old in @(Get-ChildItem -LiteralPath $Dir -Directory -Force -Filter '.hot-old-*' -ErrorAction SilentlyContinue)) {
    Remove-Item -LiteralPath $old.FullName -Recurse -Force -ErrorAction SilentlyContinue
  }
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
    # Brief pause so Windows releases DLL file handles cleanly.
    Start-Sleep -Milliseconds 250
  }
}

if ($Channel -eq 'canary') {
  $appName = 'ApexCode Canary'
  $exeName = 'ApexCode Canary.exe'
  $shortcutName = 'ApexCode Canary.lnk'
  $regKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApexCodeCanary'
  $shortcutDescription = 'ApexCode Canary -- Native desktop shell for Apex (Canary)'
} else {
  $appName = 'ApexCode'
  $exeName = 'ApexCode.exe'
  $shortcutName = 'ApexCode.lnk'
  $regKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApexCode'
  $shortcutDescription = 'ApexCode -- Native desktop shell for Apex'
}

if (-not $InstallDir) {
  if (-not $env:LOCALAPPDATA) { Fail 1 'LOCALAPPDATA is not set; pass -InstallDir' }
  $InstallDir = Join-Path (Join-Path $env:LOCALAPPDATA 'Programs') $appName
}
$InstallDir = Resolve-FullPath $InstallDir

if (-not $StartMenuDir) {
  $StartMenuDir = [Environment]::GetFolderPath('Programs')
}
if (-not $DesktopDir) {
  $DesktopDir = [Environment]::GetFolderPath('Desktop')
}

$exeDest = Join-Path $InstallDir $exeName
$iconSrc = Join-Path (Join-Path (Join-Path (Join-Path $repo 'app') 'build') 'windows') 'icon.ico'
$iconDest = Join-Path $InstallDir 'icon.ico'
$uninstallSrc = Join-Path $PSScriptRoot 'uninstall-apexcode.ps1'
$uninstallDest = Join-Path $InstallDir 'uninstall.ps1'
$markPath = Join-Path $InstallDir $markName

# Preflight checks.
if ($BundleDir -and $Bin) {
  Fail 64 'pass either -BundleDir or -Bin, not both'
}
if ($BundleDir) {
  if (-not (Test-Path -LiteralPath $BundleDir -PathType Container)) {
    Fail 1 "bundle directory not found: $BundleDir"
  }
  $bundleExe = Join-Path $BundleDir $exeName
  if (-not (Test-Path -LiteralPath $bundleExe -PathType Leaf)) {
    Fail 1 "bundle directory missing ${exeName}: $BundleDir"
  }
} elseif ($Bin) {
  if (-not (Test-Path -LiteralPath $Bin -PathType Leaf)) {
    Fail 1 "binary not found: $Bin"
  }
} else {
  $buildScript = Join-Path $PSScriptRoot 'build-apexcode-windows.ps1'
  if (-not (Test-Path -LiteralPath $buildScript -PathType Leaf)) {
    Fail 1 "build script not found: $buildScript (or pass -BundleDir / -Bin)"
  }
  if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Fail 2 'go is required on PATH to build ApexCode (or pass -BundleDir / -Bin)'
  }
  if (-not $SkipFrontend.IsPresent) {
    if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
      Fail 2 'npm is required on PATH to build the frontend (or pass -SkipFrontend / -BundleDir / -Bin)'
    }
  }
}

# Safety: do not clobber a non-empty directory that ApexCode did not install.
if ((Test-Path -LiteralPath $InstallDir) -and -not (Test-Path -LiteralPath $markPath)) {
  $existing = @(Get-ChildItem -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue)
  if ($existing.Count -gt 0) {
    Fail 1 "$InstallDir already exists and was not installed by $appName; choose another -InstallDir or clear it first"
  }
}

$stageDir = $null
try {
  $sourceBundle = $null
  if ($BundleDir) {
    $sourceBundle = Resolve-FullPath $BundleDir
  } elseif (-not $Bin) {
    $stageDir = Join-Path ([IO.Path]::GetTempPath()) ("apexcode-install-stage-" + [guid]::NewGuid().ToString('N'))
    Write-Host "[1/2] Building $appName Windows CEF bundle..."
    $buildArgs = @{
      Channel = $Channel
      OutDir  = $stageDir
    }
    if ($CefDir) { $buildArgs['CefDir'] = $CefDir }
    if ($SkipFrontend.IsPresent) { $buildArgs['SkipFrontend'] = $true }
    if ($SkipHelpers.IsPresent) { $buildArgs['SkipHelpers'] = $true }

    $oldPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
      & (Join-Path $PSScriptRoot 'build-apexcode-windows.ps1') @buildArgs
      $buildRc = $LASTEXITCODE
    } finally {
      $ErrorActionPreference = $oldPref
    }
    if ($buildRc -ne 0) {
      Fail 1 "build-apexcode-windows.ps1 failed ($buildRc)"
    }
    $sourceBundle = $stageDir
  }

  $isSelfUpdate = $HotSwap.IsPresent -or (Test-DirHasAncestorProcess -Dir $InstallDir)
  if ($isSelfUpdate) {
    Write-Host "[2/2] Self-updating running $appName via hot-swap into $InstallDir..."
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    Remove-StaleHotOldDirs -Dir $InstallDir
  } else {
    # Stop any running processes rooted inside InstallDir (main exe, apexcode-helper.exe, etc.).
    Stop-ProcessesInDir -Dir $InstallDir
    Write-Host "[2/2] Installing $appName to $InstallDir..."
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  }

  if ($sourceBundle) {
    if ($sourceBundle -ine $InstallDir) {
      if ($isSelfUpdate) {
        $hotOldDir = Join-Path $InstallDir ('.hot-old-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
        Move-TreeFilesToArchive -SourceDir $InstallDir -ArchiveDir $hotOldDir
        try { (Get-Item -LiteralPath $hotOldDir -Force).Attributes = 'Hidden' } catch {}
        Copy-DirectoryContents -SourceDir $sourceBundle -DestDir $InstallDir
      } else {
        # Clear previous ApexCode-owned runtime files so stale DLLs do not linger across upgrades.
        foreach ($oldItem in @(Get-ChildItem -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue)) {
          Remove-Item -LiteralPath $oldItem.FullName -Recurse -Force
        }
        Copy-DirectoryContents -SourceDir $sourceBundle -DestDir $InstallDir
      }
    }
  } else {
    # Legacy / test compatibility mode: -Bin copies the binary plus any CEF/helper siblings present alongside it.
    $binFull = Resolve-FullPath $Bin
    $binDir = ([IO.Path]::GetDirectoryName($binFull)).TrimEnd('\', '/')
    if ($binFull -ine $exeDest) {
      Copy-Item -LiteralPath $binFull -Destination $exeDest -Force
    }
    if ($binDir -ine $InstallDir) {
      $hasLibCef = Test-Path -LiteralPath (Join-Path $binDir 'libcef.dll') -PathType Leaf
      $knownFiles = @(
        'apexcode-cef.dll',
        'apexcode-helper.exe',
        'libcef.dll',
        'chrome_elf.dll',
        'd3dcompiler_47.dll',
        'dxcompiler.dll',
        'dxil.dll',
        'libEGL.dll',
        'libGLESv2.dll',
        'vk_swiftshader.dll',
        'vulkan-1.dll',
        'vk_swiftshader_icd.json',
        'v8_context_snapshot.bin',
        'snapshot_blob.bin',
        'icudtl.dat',
        'icon.ico'
      )
      $runtimeExts = @('.dll', '.bin', '.dat', '.pak')

      foreach ($item in @(Get-ChildItem -LiteralPath $binDir -File -ErrorAction SilentlyContinue)) {
        if ($item.FullName -ieq $binFull) { continue }
        $nameLower = $item.Name.ToLowerInvariant()
        $extLower = $item.Extension.ToLowerInvariant()
        if ($nameLower.StartsWith('libcef_dll_wrapper')) { continue }
        $shouldCopy = ($knownFiles -contains $nameLower) -or ($extLower -eq '.pak')
        if (-not $shouldCopy -and $hasLibCef) {
          $shouldCopy = ($runtimeExts -contains $extLower)
        }
        if ($shouldCopy) {
          Copy-Item -LiteralPath $item.FullName -Destination (Join-Path $InstallDir $item.Name) -Force
        }
      }

      foreach ($subDirName in @('locales', 'helpers')) {
        $subSrc = Join-Path $binDir $subDirName
        if (Test-Path -LiteralPath $subSrc -PathType Container) {
          Copy-DirectoryContents -SourceDir $subSrc -DestDir (Join-Path $InstallDir $subDirName)
        }
      }
    }
  }

  if ((-not (Test-Path -LiteralPath $iconDest -PathType Leaf)) -and (Test-Path -LiteralPath $iconSrc -PathType Leaf)) {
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

  $startLink = Join-Path $StartMenuDir $shortcutName
  New-Shortcut -ShortcutPath $startLink -TargetPath $exeDest -IconPath $iconDest -Description $shortcutDescription

  $desktopLink = ''
  if ($DesktopShortcut.IsPresent -and $DesktopDir) {
    $desktopLink = Join-Path $DesktopDir $shortcutName
    New-Shortcut -ShortcutPath $desktopLink -TargetPath $exeDest -IconPath $iconDest -Description $shortcutDescription
  }

  if (-not $NoUninstallEntry.IsPresent) {
    $version = '0.1.0'
    $infoPath = Join-Path (Join-Path (Join-Path (Join-Path $repo 'app') 'build') 'windows') 'info.json'
    if (Test-Path -LiteralPath $infoPath -PathType Leaf) {
      try {
        $info = Get-Content -LiteralPath $infoPath -Raw | ConvertFrom-Json
        if ($info.fixed.file_version) { $version = [string]$info.fixed.file_version }
      } catch {}
    }
    New-Item -Path $regKey -Force | Out-Null
    $totalBytes = (Get-ChildItem -LiteralPath $InstallDir -Recurse -File -ErrorAction SilentlyContinue | Measure-Object -Property Length -Sum).Sum
    if (-not $totalBytes) { $totalBytes = 0 }
    $sizeKB = [int][Math]::Ceiling($totalBytes / 1024)
    $uninstallCmd = "powershell.exe -NoProfile -ExecutionPolicy Bypass -File `"$uninstallDest`" -Channel $Channel -InstallDir `"$InstallDir`""
    Set-ItemProperty -Path $regKey -Name 'DisplayName' -Value $appName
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

  if ($isSelfUpdate) {
    Write-Host "[ok] $appName hot-swapped in place -> $exeDest (restart $appName to run the new build)" -ForegroundColor Green
  } else {
    Write-Host "[ok] $appName installed -> $exeDest" -ForegroundColor Green
  }
  Write-Host "     Start Menu: $startLink"
  if ($desktopLink) { Write-Host "     Desktop:    $desktopLink" }
  Write-Host '     (apex CLI and T3 Code skills were not modified)'

  if ($Launch.IsPresent) {
    Start-Process -FilePath $exeDest -WorkingDirectory $env:USERPROFILE | Out-Null
  }
} finally {
  if ($stageDir -and (Test-Path -LiteralPath $stageDir)) {
    Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}

exit 0
