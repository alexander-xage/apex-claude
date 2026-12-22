<#
.SYNOPSIS
  Fetches and verifies the pinned CEF 156 minimal binary distribution from Spotify CDN.
  Writes ONLY the extracted SDK directory path to stdout; all progress and errors go to stderr.

.PARAMETER Platform
  Target CEF platform ('windows64' or 'windowsarm64'). Auto-detected from host OS architecture when omitted.

.PARAMETER CacheDir
  Cache directory for downloaded archives and extracted SDKs.
  Defaults to $env:APEXCODE_CEF_CACHE, else Join-Path $env:LOCALAPPDATA 'apexcode-cef'.
#>
[CmdletBinding()]
param(
  [string]$Platform,
  [string]$CacheDir
)

$ErrorActionPreference = 'Stop'

$CefVersion = '156.0.35+gee5e2fa+chromium-156.0.8078.149'
$CdnBase = 'https://cef-builds.spotifycdn.com'

function Write-Log {
  param([string]$Message)
  [Console]::Error.WriteLine($Message)
}

function Fail {
  param([string]$Message)
  [Console]::Error.WriteLine("fetch-cef: $Message")
  exit 1
}

function Detect-Platform {
  param([string]$Explicit)
  if ($Explicit) {
    return $Explicit
  }
  $arch = $null
  try {
    $arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
  } catch {
    $arch = $env:PROCESSOR_ARCHITECTURE
  }
  switch -Regex ($arch) {
    '^(X64|AMD64|x86_64)$' { return 'windows64' }
    '^(Arm64|ARM64|aarch64)$' { return 'windowsarm64' }
    default { Fail "unsupported host architecture '$arch' (pass -Platform windows64 or windowsarm64)" }
  }
}

$Platform = Detect-Platform -Explicit $Platform

switch ($Platform) {
  'windows64' {
    $ExpectedSha1 = '637c2ca5b4d0ba851a19dd906517ad4373f8eae6'
    $MarkerRel = Join-Path 'Release' 'libcef.dll'
  }
  'windowsarm64' {
    $ExpectedSha1 = 'd1dab54342616791468857749e3a247ff0d8689b'
    $MarkerRel = Join-Path 'Release' 'libcef.dll'
  }
  default {
    Fail "unknown platform '$Platform' (expected windows64 or windowsarm64)"
  }
}

if (-not $CacheDir) {
  if ($env:APEXCODE_CEF_CACHE) {
    $CacheDir = $env:APEXCODE_CEF_CACHE
  } elseif ($env:LOCALAPPDATA) {
    $CacheDir = Join-Path $env:LOCALAPPDATA 'apexcode-cef'
  } else {
    Fail 'LOCALAPPDATA is not set; set APEXCODE_CEF_CACHE or pass -CacheDir'
  }
}

$DirName = "cef_binary_${CefVersion}_${Platform}_minimal"
$Tarball = "${DirName}.tar.xz"
$DestDir = Join-Path $CacheDir $DirName
$HeaderMarker = Join-Path (Join-Path $DestDir 'include') 'cef_api_hash.h'
$BinMarker = Join-Path $DestDir $MarkerRel

# Fast path: already extracted and intact.
if ((Test-Path -LiteralPath $HeaderMarker -PathType Leaf) -and (Test-Path -LiteralPath $BinMarker -PathType Leaf)) {
  Write-Output $DestDir
  exit 0
}

New-Item -ItemType Directory -Force -Path $CacheDir | Out-Null
$Archive = Join-Path $CacheDir $Tarball
$UrlEncodedTarball = $Tarball.Replace('+', '%2B')
$DownloadUrl = "${CdnBase}/${UrlEncodedTarball}"

function Test-Sha1 {
  param([string]$FilePath, [string]$Expected)
  if (-not (Test-Path -LiteralPath $FilePath -PathType Leaf)) {
    return $false
  }
  $actual = (Get-FileHash -LiteralPath $FilePath -Algorithm SHA1).Hash.ToLowerInvariant()
  return ($actual -eq $Expected.ToLowerInvariant())
}

if (-not (Test-Sha1 -FilePath $Archive -Expected $ExpectedSha1)) {
  Write-Log "fetch-cef: downloading ${Tarball}..."
  $TmpArchive = "${Archive}.tmp.${PID}"
  try {
    $curlExe = $null
    $sysCurl = Join-Path $env:SystemRoot 'System32\curl.exe'
    if (Test-Path -LiteralPath $sysCurl -PathType Leaf) {
      $curlExe = $sysCurl
    } else {
      $cmd = Get-Command curl.exe -ErrorAction SilentlyContinue
      if ($cmd) { $curlExe = $cmd.Source }
    }

    if ($curlExe) {
      $prevPref = $ErrorActionPreference
      $ErrorActionPreference = 'Continue'
      try {
        & $curlExe -fSL --retry 3 --retry-delay 2 -o $TmpArchive $DownloadUrl 2>&1 | ForEach-Object {
          [Console]::Error.WriteLine("$_")
        }
        $curlRc = $LASTEXITCODE
      } finally {
        $ErrorActionPreference = $prevPref
      }
      if ($curlRc -ne 0) {
        Fail "curl download failed with exit code $curlRc"
      }
    } else {
      $prevProgress = $ProgressPreference
      $ProgressPreference = 'SilentlyContinue'
      try {
        Invoke-WebRequest -Uri $DownloadUrl -OutFile $TmpArchive -UseBasicParsing
      } finally {
        $ProgressPreference = $prevProgress
      }
    }

    if (-not (Test-Sha1 -FilePath $TmpArchive -Expected $ExpectedSha1)) {
      Fail "SHA-1 mismatch for ${Tarball} (expected ${ExpectedSha1})"
    }
    Move-Item -LiteralPath $TmpArchive -Destination $Archive -Force
  } finally {
    if (Test-Path -LiteralPath $TmpArchive -PathType Leaf) {
      Remove-Item -LiteralPath $TmpArchive -Force -ErrorAction SilentlyContinue
    }
  }
}

Write-Log "fetch-cef: extracting ${Tarball} to ${CacheDir}..."
$TarExe = $null
$SysTar = Join-Path $env:SystemRoot 'System32\tar.exe'
if (Test-Path -LiteralPath $SysTar -PathType Leaf) {
  $TarExe = $SysTar
} else {
  $cmd = Get-Command tar.exe -ErrorAction SilentlyContinue
  if ($cmd) { $TarExe = $cmd.Source }
}
if (-not $TarExe) {
  Fail 'tar.exe not found (required to extract .tar.xz)'
}

$TmpExtract = Join-Path $CacheDir ".extract.${PID}"
try {
  New-Item -ItemType Directory -Force -Path $TmpExtract | Out-Null
  $prevPref = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    & $TarExe -xJf $Archive -C $TmpExtract 2>&1 | ForEach-Object {
      [Console]::Error.WriteLine("$_")
    }
    $tarRc = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $prevPref
  }
  if ($tarRc -ne 0) {
    Fail "tar extraction failed with exit code $tarRc"
  }

  $ExtractedRoot = Join-Path $TmpExtract $DirName
  $ExtHeader = Join-Path (Join-Path $ExtractedRoot 'include') 'cef_api_hash.h'
  $ExtBin = Join-Path $ExtractedRoot $MarkerRel
  if (-not ((Test-Path -LiteralPath $ExtHeader -PathType Leaf) -and (Test-Path -LiteralPath $ExtBin -PathType Leaf))) {
    Fail 'extracted archive missing expected CEF files'
  }

  if (Test-Path -LiteralPath $DestDir) {
    Remove-Item -LiteralPath $DestDir -Recurse -Force
  }
  Move-Item -LiteralPath $ExtractedRoot -Destination $DestDir
} finally {
  if (Test-Path -LiteralPath $TmpExtract) {
    Remove-Item -LiteralPath $TmpExtract -Recurse -Force -ErrorAction SilentlyContinue
  }
}

Write-Output $DestDir
