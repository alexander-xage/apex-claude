<#
.SYNOPSIS
  build-apexcode-windows.ps1 -- build and assemble the Windows CEF 156 ApexCode runtime bundle.

.DESCRIPTION
  Builds ApexCode on Windows with zero CGO (CGO_ENABLED=0) by compiling:
    1. apexcode-cef.dll    (native C CEF 156 bridge from app/internal/cefhost/bridge.c + platform_windows.c)
    2. apexcode-helper.exe (CEF subprocess helper from app/cmd/cef-helper/main.c)
    3. Optional Windows icon + PerMonitorV2 DPI manifest .syso resource (always cleaned up after build)
    4. ApexCode.exe or "ApexCode Canary.exe" (pure-Go binary with -tags "production,cef")
    5. Cross-compiled apex-remote helpers + checksums.json under helpers\
    6. CEF 156 runtime binaries (Release\*) and resources (Resources\*, including locales\)

  Runs on Windows PowerShell 5.1 and PowerShell 7+.

.PARAMETER Channel
  Build channel: 'active' (default, produces ApexCode.exe) or 'canary' (produces ApexCode Canary.exe
  with BuildChannel=canary).

.PARAMETER OutDir
  Output directory for the assembled runtime bundle.
  Default: dist\windows (active) or dist\windows-canary (canary).

.PARAMETER CefDir
  Path to an extracted CEF 156 minimal Windows SDK directory. When omitted, scripts/fetch-cef.ps1
  is invoked automatically.

.PARAMETER SkipFrontend
  Skip `npm ci && npm run build` and reuse the existing app/frontend/dist bundle.

.PARAMETER SkipHelpers
  Skip cross-compiling the bundled apex-remote helpers and checksums.json.

.PARAMETER RemoteHelperVersion
  Version string embedded into apex-remote helpers and helpers/checksums.json. Default: 0.1.0.
#>
[CmdletBinding()]
param(
  [ValidateSet('active', 'canary')]
  [string]$Channel = 'active',
  [string]$OutDir,
  [string]$CefDir,
  [switch]$SkipFrontend,
  [switch]$SkipHelpers,
  [string]$RemoteHelperVersion = '0.1.0'
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent

function Fail {
  param([int]$Code, [string]$Message)
  [Console]::Error.WriteLine("build-apexcode-windows: error: $Message")
  exit $Code
}

function Escape-BatchText {
  param([string]$Text)
  if ($null -eq $Text) { return '' }
  return $Text.Replace('%', '%%')
}

function Restore-EnvVar {
  param([string]$Name, $Value)
  if ($null -eq $Value) {
    Remove-Item -Path "Env:$Name" -ErrorAction SilentlyContinue
  } else {
    Set-Item -Path "Env:$Name" -Value $Value
  }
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

# Go's internal PE linker (cmd/link/internal/loadpe) skips IMAGE_SYM_DEBUG (-2) and @feat.00,
# but rejects MSVC cvtres.exe's @comp.id symbol (IMAGE_SYM_ABSOLUTE = -1) with "sectnum < 0!".
# Re-tagging @comp.id from IMAGE_SYM_ABSOLUTE (0xFFFF) to IMAGE_SYM_DEBUG (0xFFFE) preserves
# all section/relocation/symbol indices while allowing pure-Go linking of .rsrc$01 + .rsrc$02.
function Repair-CvtresCoffForGoLinker {
  param([string]$SysoPath)
  $bytes = [IO.File]::ReadAllBytes($SysoPath)
  if ($bytes.Length -lt 20) { return }
  $symOff = [BitConverter]::ToUInt32($bytes, 8)
  $symCnt = [BitConverter]::ToUInt32($bytes, 12)
  if ($symCnt -eq 0 -or ($symOff + ($symCnt * 18)) -gt $bytes.Length) { return }
  $compId = [Text.Encoding]::ASCII.GetBytes('@comp.id')
  $modified = $false
  $i = 0
  while ($i -lt $symCnt) {
    $off = [int]$symOff + ($i * 18)
    $match = $true
    for ($k = 0; $k -lt 8; $k++) {
      if ($bytes[$off + $k] -ne $compId[$k]) { $match = $false; break }
    }
    if ($match -and $bytes[$off + 12] -eq 0xFF -and $bytes[$off + 13] -eq 0xFF) {
      $bytes[$off + 12] = 0xFE
      $bytes[$off + 13] = 0xFF
      $modified = $true
    }
    $numAux = [int]$bytes[$off + 17]
    $i += 1 + $numAux
  }
  if ($modified) {
    [IO.File]::WriteAllBytes($SysoPath, $bytes)
  }
}

# Detect host Windows architecture (supports amd64 and arm64).
$rawArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
if ($rawArch -ieq 'ARM64') {
  $goArch = 'arm64'
  $vsArch = 'arm64'
  $cvtresMachine = 'ARM64'
  $cefPlatform = 'windowsarm64'
} else {
  $goArch = 'amd64'
  $vsArch = 'amd64'
  $cvtresMachine = 'X64'
  $cefPlatform = 'windows64'
}

if ($Channel -eq 'canary') {
  $appName = 'ApexCode Canary'
  $exeName = 'ApexCode Canary.exe'
  $defaultOutLeaf = 'windows-canary'
} else {
  $appName = 'ApexCode'
  $exeName = 'ApexCode.exe'
  $defaultOutLeaf = 'windows'
}

if (-not $OutDir) {
  $OutDir = Join-Path (Join-Path $repo 'dist') $defaultOutLeaf
}
$OutDir = Resolve-FullPath $OutDir

# Preflight: required tools.
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
  Fail 2 'go is required on PATH to build ApexCode'
}
if (-not $SkipFrontend.IsPresent) {
  if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
    Fail 2 'npm is required on PATH to build the frontend (or pass -SkipFrontend)'
  }
}

# Auto-discover C toolchain: MSVC via vswhere -> cl.exe on PATH -> MinGW gcc/clang on PATH.
function Find-CToolchain {
  param([string]$Arch)

  $vswhereCandidates = @()
  if (${env:ProgramFiles(x86)}) {
    $vswhereCandidates += (Join-Path (Join-Path (Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio') 'Installer') 'vswhere.exe')
  }
  if ($env:ProgramFiles) {
    $vswhereCandidates += (Join-Path (Join-Path (Join-Path $env:ProgramFiles 'Microsoft Visual Studio') 'Installer') 'vswhere.exe')
  }
  $vswhereOnPath = Get-Command vswhere.exe -ErrorAction SilentlyContinue
  if ($vswhereOnPath) { $vswhereCandidates += $vswhereOnPath.Source }

  $vswhere = $null
  foreach ($cand in $vswhereCandidates) {
    if ($cand -and (Test-Path -LiteralPath $cand -PathType Leaf)) {
      $vswhere = $cand
      break
    }
  }

  if ($vswhere) {
    $reqs = if ($Arch -eq 'arm64') {
      @('Microsoft.VisualStudio.Component.VC.Tools.ARM64', 'Microsoft.VisualStudio.Component.VC.Tools.x86.x64')
    } else {
      @('Microsoft.VisualStudio.Component.VC.Tools.x86.x64')
    }
    foreach ($req in $reqs) {
      $oldPref = $ErrorActionPreference
      $ErrorActionPreference = 'Continue'
      try {
        $installPath = (& $vswhere -latest -products * -requires $req -property installationPath 2>$null | Select-Object -First 1)
      } finally {
        $ErrorActionPreference = $oldPref
      }
      if ($installPath) {
        $installPath = $installPath.Trim()
        $devCmd = Join-Path (Join-Path (Join-Path $installPath 'Common7') 'Tools') 'VsDevCmd.bat'
        if (Test-Path -LiteralPath $devCmd -PathType Leaf) {
          return [pscustomobject]@{
            Kind   = 'msvc-vsdev'
            DevCmd = $devCmd
            Arch   = $Arch
          }
        }
        $vcvars = Join-Path (Join-Path (Join-Path (Join-Path $installPath 'VC') 'Auxiliary') 'Build') 'vcvars64.bat'
        if (($Arch -eq 'amd64') -and (Test-Path -LiteralPath $vcvars -PathType Leaf)) {
          return [pscustomobject]@{
            Kind   = 'msvc-vcvars'
            DevCmd = $vcvars
            Arch   = $Arch
          }
        }
      }
    }
  }

  $clCmd = Get-Command cl.exe -ErrorAction SilentlyContinue
  if ($clCmd) {
    return [pscustomobject]@{ Kind = 'msvc-path'; CC = $clCmd.Source; Arch = $Arch }
  }

  $gccCmd = Get-Command gcc -ErrorAction SilentlyContinue
  if ($gccCmd) {
    return [pscustomobject]@{ Kind = 'mingw'; CC = $gccCmd.Source; Arch = $Arch }
  }

  $clangCmd = Get-Command clang -ErrorAction SilentlyContinue
  if ($clangCmd) {
    return [pscustomobject]@{ Kind = 'mingw'; CC = $clangCmd.Source; Arch = $Arch }
  }

  return $null
}

$toolchain = Find-CToolchain -Arch $vsArch
if (-not $toolchain) {
  Fail 2 'No C compiler found. Install Visual Studio 2022 Build Tools (VC Tools) or add cl.exe, gcc, or clang to PATH.'
}

# Resolve CEF 156 SDK directory (auto-invoking scripts/fetch-cef.ps1 when -CefDir is omitted).
if (-not $CefDir) {
  $fetchScript = Join-Path $PSScriptRoot 'fetch-cef.ps1'
  if (-not (Test-Path -LiteralPath $fetchScript -PathType Leaf)) {
    Fail 1 "CEF fetcher script not found: $fetchScript (pass -CefDir to supply an extracted CEF 156 SDK)"
  }
  Write-Host "[0/6] Fetching CEF 156 SDK ($cefPlatform)..."
  $oldPref = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    $fetched = @(& $fetchScript -Platform $cefPlatform)
    $fetchRc = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $oldPref
  }
  if ($fetchRc -ne 0) {
    Fail 1 "scripts/fetch-cef.ps1 failed with exit code $fetchRc"
  }
  $CefDir = ($fetched | Where-Object { $_ -and $_.ToString().Trim() } | Select-Object -Last 1)
  if (-not $CefDir) {
    Fail 1 'scripts/fetch-cef.ps1 did not print a CEF SDK directory on stdout'
  }
  $CefDir = $CefDir.ToString().Trim()
}

$CefDir = Resolve-FullPath $CefDir
$cefHeader = Join-Path (Join-Path $CefDir 'include') 'cef_api_hash.h'
$cefReleaseDir = Join-Path $CefDir 'Release'
$cefResourcesDir = Join-Path $CefDir 'Resources'
if (-not (Test-Path -LiteralPath $cefHeader -PathType Leaf)) {
  Fail 1 "CEF SDK missing include\cef_api_hash.h: $CefDir"
}
if (-not (Test-Path -LiteralPath (Join-Path $cefReleaseDir 'libcef.dll') -PathType Leaf)) {
  Fail 1 "CEF SDK missing Release\libcef.dll: $CefDir"
}
if (-not (Test-Path -LiteralPath $cefResourcesDir -PathType Container)) {
  Fail 1 "CEF SDK missing Resources directory: $CefDir"
}

$tempWorkDir = Join-Path ([IO.Path]::GetTempPath()) ("apexcode-win-build-" + [guid]::NewGuid().ToString('N'))
$objDir = Join-Path $tempWorkDir 'obj'
$appDir = Join-Path $repo 'app'
$sysoPath = Join-Path $appDir ("rsrc_windows_{0}.syso" -f $goArch)
$sysoExistedBefore = Test-Path -LiteralPath $sysoPath
$createdSyso = $false

# Runs commands in a child cmd.exe with VsDevCmd loaded (never mutating the parent PowerShell environment).
function Invoke-MsvcBatch {
  param(
    [string[]]$Lines,
    [string]$WorkDir,
    [string]$Name
  )
  $batPath = Join-Path $tempWorkDir ("step-$Name.cmd")
  $batLines = New-Object System.Collections.ArrayList
  [void]$batLines.Add('@echo off')
  if ($toolchain.Kind -eq 'msvc-vsdev') {
    $devCmdEsc = Escape-BatchText $toolchain.DevCmd
    [void]$batLines.Add("call `"$devCmdEsc`" -arch=$($toolchain.Arch) -host_arch=$($toolchain.Arch) -no_logo >nul || exit /b %ERRORLEVEL%")
  } elseif ($toolchain.Kind -eq 'msvc-vcvars') {
    $devCmdEsc = Escape-BatchText $toolchain.DevCmd
    [void]$batLines.Add("call `"$devCmdEsc`" >nul || exit /b %ERRORLEVEL%")
  }
  if ($WorkDir) {
    $workEsc = Escape-BatchText $WorkDir
    [void]$batLines.Add("cd /d `"$workEsc`" || exit /b %ERRORLEVEL%")
  }
  foreach ($line in $Lines) {
    [void]$batLines.Add($line)
  }
  [IO.File]::WriteAllText($batPath, (($batLines -join "`r`n") + "`r`n"), [Text.Encoding]::Default)

  $oldPref = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    & cmd.exe /d /c "`"$batPath`"" | Out-Host
    return [int]$LASTEXITCODE
  } finally {
    $ErrorActionPreference = $oldPref
  }
}

try {
  New-Item -ItemType Directory -Force -Path $objDir | Out-Null
  New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

  # Step 1: Svelte frontend.
  if (-not $SkipFrontend.IsPresent) {
    Write-Host '[1/6] Building ApexCode frontend...'
    $frontendDir = Join-Path $appDir 'frontend'
    Push-Location $frontendDir
    $oldPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
      if (Test-Path -LiteralPath (Join-Path $frontendDir 'package-lock.json') -PathType Leaf) {
        & npm ci
      } else {
        & npm install
      }
      if ($LASTEXITCODE -ne 0) { Fail 1 "npm install failed ($LASTEXITCODE)" }
      & npm run build
      if ($LASTEXITCODE -ne 0) { Fail 1 "npm run build failed ($LASTEXITCODE)" }
    } finally {
      $ErrorActionPreference = $oldPref
      Pop-Location
    }
  } else {
    Write-Host '[1/6] Skipping frontend build (-SkipFrontend)...'
  }

  # Step 2: Native C CEF 156 bridge DLL (apexcode-cef.dll) & subprocess helper (apexcode-helper.exe).
  $bridgeC = Join-Path (Join-Path (Join-Path $appDir 'internal') 'cefhost') 'bridge.c'
  $platformWinC = Join-Path (Join-Path (Join-Path $appDir 'internal') 'cefhost') 'platform_windows.c'
  $helperC = Join-Path (Join-Path (Join-Path $appDir 'cmd') 'cef-helper') 'main.c'
  $outDll = Join-Path $OutDir 'apexcode-cef.dll'
  $outHelper = Join-Path $OutDir 'apexcode-helper.exe'

  foreach ($src in @($bridgeC, $platformWinC, $helperC)) {
    if (-not (Test-Path -LiteralPath $src -PathType Leaf)) {
      Fail 1 "required C source not found: $src"
    }
  }

  $winBuildDir = Join-Path (Join-Path $appDir 'build') 'windows'
  $manifestFile = Join-Path $winBuildDir 'apexcode.exe.manifest'
  if (-not (Test-Path -LiteralPath $manifestFile -PathType Leaf)) {
    $manifestFile = Join-Path $winBuildDir 'wails.exe.manifest'
  }
  $hasManifest = Test-Path -LiteralPath $manifestFile -PathType Leaf

  Write-Host "[2/6] Compiling apexcode-cef.dll & apexcode-helper.exe ($($toolchain.Kind))..."
  if ($toolchain.Kind -like 'msvc-*') {
    $cefEsc = Escape-BatchText $CefDir
    $bridgeEsc = Escape-BatchText $bridgeC
    $platEsc = Escape-BatchText $platformWinC
    $helperEsc = Escape-BatchText $helperC
    $dllEsc = Escape-BatchText $outDll
    $helperOutEsc = Escape-BatchText $outHelper
    $impLibEsc = Escape-BatchText (Join-Path $objDir 'apexcode-cef.lib')
    $helperManifestFlags = ''
    if ($hasManifest) {
      # Embed the Windows 10/11 compatibility + PerMonitorV2 manifest into apexcode-helper.exe so
      # Chromium 156's GPU subprocess sees real Windows 10/11 version (avoids GPU CHECK crash 0x80000003).
      $manEsc = Escape-BatchText $manifestFile
      $helperManifestFlags = " /MANIFEST:EMBED /MANIFESTINPUT:`"$manEsc`""
    }

    $rc = Invoke-MsvcBatch -Name 'cef-dll' -WorkDir $objDir -Lines @(
      "cl.exe /nologo /O2 /MT /LD /DCEFHOST_BUILD_DLL /I`"$cefEsc`" `"$bridgeEsc`" `"$platEsc`" /Fe:`"$dllEsc`" /link /IMPLIB:`"$impLibEsc`" user32.lib ole32.lib uuid.lib ws2_32.lib shell32.lib dwmapi.lib gdi32.lib || exit /b %ERRORLEVEL%"
    )
    if ($rc -ne 0) { Fail 1 "compiling apexcode-cef.dll with cl.exe failed ($rc)" }

    $rc = Invoke-MsvcBatch -Name 'cef-helper' -WorkDir $objDir -Lines @(
      "cl.exe /nologo /O2 /MT /I`"$cefEsc`" `"$helperEsc`" /Fe:`"$helperOutEsc`" /link /SUBSYSTEM:WINDOWS$helperManifestFlags || exit /b %ERRORLEVEL%"
    )
    if ($rc -ne 0) { Fail 1 "compiling apexcode-helper.exe with cl.exe failed ($rc)" }
  } else {
    $cc = $toolchain.CC
    $oldPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
      & $cc -O2 -shared -DCEFHOST_BUILD_DLL "-I$CefDir" $bridgeC $platformWinC -o $outDll -luser32 -lole32 -luuid -lws2_32 -lshell32 -ldwmapi -lgdi32
      if ($LASTEXITCODE -ne 0) { Fail 1 "compiling apexcode-cef.dll with $cc failed ($LASTEXITCODE)" }
      $helperExtra = @()
      $windresForHelper = Get-Command windres -ErrorAction SilentlyContinue
      if ($hasManifest -and $windresForHelper) {
        $helperRc = Join-Path $tempWorkDir 'helper-manifest.rc'
        $helperResObj = Join-Path $objDir 'helper-manifest.o'
        [IO.File]::WriteAllText($helperRc, ("1 24 `"{0}`"`n" -f $manifestFile.Replace('\', '/')), (New-Object System.Text.UTF8Encoding($false)))
        & $windresForHelper.Source -i $helperRc -o $helperResObj -O coff
        if ($LASTEXITCODE -eq 0 -and (Test-Path -LiteralPath $helperResObj -PathType Leaf)) {
          $helperExtra += $helperResObj
        }
      }
      & $cc -O2 -mwindows "-I$CefDir" $helperC @helperExtra -o $outHelper
      if ($LASTEXITCODE -ne 0) { Fail 1 "compiling apexcode-helper.exe with $cc failed ($LASTEXITCODE)" }
    } finally {
      $ErrorActionPreference = $oldPref
    }
  }

  # Step 3: Optional Windows icon + PerMonitorV2 DPI manifest .syso resource (always cleaned in finally).
  Write-Host '[3/6] Preparing optional Windows icon/manifest resource (.syso)...'
  $repoRc = Join-Path $winBuildDir 'apexcode.rc'
  $iconFile = Join-Path $winBuildDir 'icon.ico'

  $rcProductName = $appName
  $rcInternalName = $appName
  $rcOrigFilename = $exeName
  $rcFileDesc = if ($Channel -eq 'canary') { 'Native desktop shell for Apex (Canary)' } else { 'Native desktop shell for Apex' }
  $rcVersionStr = '0.1.0'
  $infoJsonPath = Join-Path $winBuildDir 'info.json'
  if (Test-Path -LiteralPath $infoJsonPath -PathType Leaf) {
    try {
      $infoObj = Get-Content -LiteralPath $infoJsonPath -Raw | ConvertFrom-Json
      if ($infoObj.fixed.file_version) { $rcVersionStr = [string]$infoObj.fixed.file_version }
    } catch {}
  }
  $verParts = @($rcVersionStr -split '\.')
  $verNums = @()
  for ($vi = 0; $vi -lt 4; $vi++) {
    $n = 0
    if ($vi -lt $verParts.Count -and [int]::TryParse(($verParts[$vi] -replace '[^0-9].*$', ''), [ref]$n)) {
      $verNums += $n
    } else {
      $verNums += 0
    }
  }
  $rcVersionCsv = ($verNums -join ',')

  $rcInput = $null
  $useRepoRc = Test-Path -LiteralPath $repoRc -PathType Leaf
  if ($useRepoRc) {
    $rcInput = $repoRc
  } else {
    $inlineLines = New-Object System.Collections.ArrayList
    if (Test-Path -LiteralPath $iconFile -PathType Leaf) {
      [void]$inlineLines.Add(("101 ICON `"{0}`"" -f $iconFile.Replace('\', '/')))
    }
    if (Test-Path -LiteralPath $manifestFile -PathType Leaf) {
      [void]$inlineLines.Add(("1 24 `"{0}`"" -f $manifestFile.Replace('\', '/')))
    }
    if ($inlineLines.Count -gt 0) {
      $rcInput = Join-Path $tempWorkDir 'apexcode.rc'
      [IO.File]::WriteAllText($rcInput, (($inlineLines -join "`n") + "`n"), (New-Object System.Text.UTF8Encoding($false)))
    }
  }

  if ($rcInput -and -not $sysoExistedBefore) {
    if ($toolchain.Kind -like 'msvc-*') {
      $createdSyso = $true
      $resFile = Join-Path $tempWorkDir 'apexcode.res'
      $rcInEsc = Escape-BatchText $rcInput
      $resEsc = Escape-BatchText $resFile
      $sysoEsc = Escape-BatchText $sysoPath
      $winBuildEsc = Escape-BatchText $winBuildDir
      $rcDefines = ''
      if ($useRepoRc) {
        $rcDefines = @(
          ('/d "APEXCODE_PRODUCT_NAME=\"{0}\""' -f (Escape-BatchText $rcProductName)),
          ('/d "APEXCODE_INTERNAL_NAME=\"{0}\""' -f (Escape-BatchText $rcInternalName)),
          ('/d "APEXCODE_ORIG_FILENAME=\"{0}\""' -f (Escape-BatchText $rcOrigFilename)),
          ('/d "APEXCODE_FILE_DESC=\"{0}\""' -f (Escape-BatchText $rcFileDesc)),
          ('/d "APEXCODE_VERSION_STR=\"{0}\""' -f (Escape-BatchText $rcVersionStr)),
          ('/d "APEXCODE_VERSION_CSV={0}"' -f (Escape-BatchText $rcVersionCsv))
        ) -join ' '
      }
      $rsrcRc = Invoke-MsvcBatch -Name 'rsrc' -WorkDir $winBuildDir -Lines @(
        'where rc.exe >nul 2>&1 || exit /b 99',
        'where cvtres.exe >nul 2>&1 || exit /b 99',
        "rc.exe /nologo $rcDefines /i `"$winBuildEsc`" /fo `"$resEsc`" `"$rcInEsc`" || exit /b %ERRORLEVEL%",
        "cvtres.exe /nologo /MACHINE:$cvtresMachine /OUT:`"$sysoEsc`" `"$resEsc`" || exit /b %ERRORLEVEL%"
      )
      if ($rsrcRc -eq 0 -and (Test-Path -LiteralPath $sysoPath -PathType Leaf)) {
        Repair-CvtresCoffForGoLinker -SysoPath $sysoPath
      } elseif ($rsrcRc -eq 99) {
        $createdSyso = $false
        Write-Host '      (rc.exe/cvtres.exe not found in VS environment; skipping optional .syso)'
      } else {
        Write-Warning "build-apexcode-windows: resource compilation failed ($rsrcRc); continuing without .syso"
        if (Test-Path -LiteralPath $sysoPath) { Remove-Item -LiteralPath $sysoPath -Force -ErrorAction SilentlyContinue }
      }
    } else {
      $windres = Get-Command windres -ErrorAction SilentlyContinue
      if ($windres) {
        $createdSyso = $true
        $oldPref = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
          $windresArgs = @('-I', $winBuildDir, '-i', $rcInput, '-o', $sysoPath, '-O', 'coff')
          if ($useRepoRc) {
            $windresArgs = @(
              ("-DAPEXCODE_PRODUCT_NAME=`"$rcProductName`""),
              ("-DAPEXCODE_INTERNAL_NAME=`"$rcInternalName`""),
              ("-DAPEXCODE_ORIG_FILENAME=`"$rcOrigFilename`""),
              ("-DAPEXCODE_FILE_DESC=`"$rcFileDesc`""),
              ("-DAPEXCODE_VERSION_STR=`"$rcVersionStr`""),
              ("-DAPEXCODE_VERSION_CSV=$rcVersionCsv")
            ) + $windresArgs
          }
          & $windres.Source @windresArgs
          if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $sysoPath -PathType Leaf)) {
            Write-Warning "build-apexcode-windows: windres failed ($LASTEXITCODE); continuing without .syso"
            if (Test-Path -LiteralPath $sysoPath) { Remove-Item -LiteralPath $sysoPath -Force -ErrorAction SilentlyContinue }
          }
        } finally {
          $ErrorActionPreference = $oldPref
        }
      } else {
        Write-Host '      (windres not found on PATH; skipping optional .syso)'
      }
    }
  }

  # Step 4: Build pure-Go ApexCode binary with CGO_ENABLED=0 and -tags "production,cef".
  Write-Host "[4/6] Building $exeName (channel=$Channel, CGO_ENABLED=0, -tags production,cef)..."
  $outExe = Join-Path $OutDir $exeName
  $ldflags = if ($Channel -eq 'canary') {
    '-w -s -H=windowsgui -X apex/app/internal/shell.BuildChannel=canary'
  } else {
    '-w -s -H=windowsgui'
  }

  $oldCgo = $env:CGO_ENABLED
  $oldGoos = $env:GOOS
  $oldGoarch = $env:GOARCH
  $oldGowork = $env:GOWORK
  Push-Location $appDir
  $oldPref = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = $goArch
    $env:GOWORK = ''
    & go build -tags 'production,cef' -trimpath "-ldflags=$ldflags" -o $outExe .
    $goRc = $LASTEXITCODE
  } finally {
    Restore-EnvVar 'CGO_ENABLED' $oldCgo
    Restore-EnvVar 'GOOS' $oldGoos
    Restore-EnvVar 'GOARCH' $oldGoarch
    Restore-EnvVar 'GOWORK' $oldGowork
    $ErrorActionPreference = $oldPref
    Pop-Location
  }
  if ($goRc -ne 0) { Fail 1 "go build for $exeName failed ($goRc)" }

  # Step 5: Cross-compile apex-remote helpers + checksums.json.
  if (-not $SkipHelpers.IsPresent) {
    Write-Host "[5/6] Cross-compiling apex-remote helpers (v$RemoteHelperVersion)..."
    $helpersOut = Join-Path $OutDir 'helpers'
    New-Item -ItemType Directory -Force -Path $helpersOut | Out-Null

    $targets = @(
      @{ OS = 'darwin';  Arch = 'arm64'; File = 'apex-remote-darwin-arm64' },
      @{ OS = 'linux';   Arch = 'amd64'; File = 'apex-remote-linux-amd64' },
      @{ OS = 'linux';   Arch = 'arm64'; File = 'apex-remote-linux-arm64' },
      @{ OS = 'windows'; Arch = 'amd64'; File = 'apex-remote-windows-amd64.exe' }
    )

    $oldCgo = $env:CGO_ENABLED
    $oldGoos = $env:GOOS
    $oldGoarch = $env:GOARCH
    $oldGowork = $env:GOWORK
    Push-Location $repo
    $oldPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
      $env:CGO_ENABLED = '0'
      $env:GOWORK = 'off'
      foreach ($t in $targets) {
        $env:GOOS = $t.OS
        $env:GOARCH = $t.Arch
        $destBin = Join-Path $helpersOut $t.File
        & go build -trimpath "-ldflags=-w -s -X main.Version=$RemoteHelperVersion" -o $destBin ./cmd/apex-remote
        if ($LASTEXITCODE -ne 0) {
          Fail 1 "go build for $($t.File) failed ($LASTEXITCODE)"
        }
      }
    } finally {
      Restore-EnvVar 'CGO_ENABLED' $oldCgo
      Restore-EnvVar 'GOOS' $oldGoos
      Restore-EnvVar 'GOARCH' $oldGoarch
      Restore-EnvVar 'GOWORK' $oldGowork
      $ErrorActionPreference = $oldPref
      Pop-Location
    }

    # Write helpers/checksums.json matching Makefile's write_helpers_checksums schema (UTF-8 no BOM, LF).
    $entries = New-Object System.Collections.ArrayList
    foreach ($t in $targets) {
      $destBin = Join-Path $helpersOut $t.File
      if (-not (Test-Path -LiteralPath $destBin -PathType Leaf)) { continue }
      $hash = (Get-FileHash -LiteralPath $destBin -Algorithm SHA256).Hash.ToLowerInvariant()
      $size = (Get-Item -LiteralPath $destBin).Length
      [void]$entries.Add(("    {{`"os`": `"{0}`", `"arch`": `"{1}`", `"filename`": `"{2}`", `"sha256`": `"{3}`", `"sizeBytes`": {4}}}" -f $t.OS, $t.Arch, $t.File, $hash, $size))
    }
    $escapedVer = $RemoteHelperVersion.Replace('\', '\\').Replace('"', '\"')
    $manifestJson = "{`n  `"version`": `"$escapedVer`",`n  `"protocolVersion`": 1,`n  `"binaries`": [`n" + ($entries -join ",`n") + "`n  ]`n}`n"
    $manifestPath = Join-Path $helpersOut 'checksums.json'
    [IO.File]::WriteAllText($manifestPath, $manifestJson, (New-Object System.Text.UTF8Encoding($false)))
  } else {
    Write-Host '[5/6] Skipping apex-remote helpers (-SkipHelpers)...'
  }

  # Step 6: Assemble CEF runtime files, resources, icon.ico, and strip linker junk.
  Write-Host "[6/6] Assembling CEF 156 runtime files into $OutDir..."
  $allowedReleaseExts = @('.dll', '.bin', '.dat', '.json')
  foreach ($item in @(Get-ChildItem -LiteralPath $cefReleaseDir -File)) {
    $nameLower = $item.Name.ToLowerInvariant()
    $extLower = $item.Extension.ToLowerInvariant()
    if ($nameLower.StartsWith('libcef_dll_wrapper')) { continue }
    if ($extLower -eq '.lib' -or $extLower -eq '.pdb') { continue }
    if ($allowedReleaseExts -contains $extLower) {
      Copy-Item -LiteralPath $item.FullName -Destination (Join-Path $OutDir $item.Name) -Force
    }
  }

  Copy-DirectoryContents -SourceDir $cefResourcesDir -DestDir $OutDir

  if (Test-Path -LiteralPath $iconFile -PathType Leaf) {
    Copy-Item -LiteralPath $iconFile -Destination (Join-Path $OutDir 'icon.ico') -Force
  }

  # Remove any stray linker/compiler artifacts from OutDir.
  foreach ($junk in @(Get-ChildItem -LiteralPath $OutDir -File | Where-Object {
      $ext = $_.Extension.ToLowerInvariant()
      $ext -eq '.obj' -or $ext -eq '.exp' -or $ext -eq '.lib' -or $ext -eq '.pdb'
    })) {
    Remove-Item -LiteralPath $junk.FullName -Force -ErrorAction SilentlyContinue
  }

  Write-Host "[ok] $appName Windows bundle assembled -> $OutDir" -ForegroundColor Green
  Write-Host "     Executable: $outExe"
} finally {
  if ($createdSyso -and (Test-Path -LiteralPath $sysoPath)) {
    Remove-Item -LiteralPath $sysoPath -Force -ErrorAction SilentlyContinue
  }
  if (Test-Path -LiteralPath $tempWorkDir) {
    Remove-Item -LiteralPath $tempWorkDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}

exit 0
