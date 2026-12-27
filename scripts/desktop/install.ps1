# Installs the Mochy desktop app on Windows:
#   irm https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.ps1 | iex
# To pass a custom download folder or release URL:
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.ps1))) -DownloadUrl <download-url>
# It downloads the zip for this PC's CPU, checks it against SHA256SUMS, puts
# Mochy.exe in %LOCALAPPDATA%\Programs\Mochy, and creates a Start Menu shortcut.
# Files downloaded via PowerShell carry no Mark of the Web (Zone.Identifier),
# so the unsigned binary opens without SmartScreen blocking an extracted zip.
# -DownloadUrl (or MOCHY_DOWNLOAD_URL) is the URL or local folder holding the
# packages and SHA256SUMS; it defaults to the latest GitHub release.
# MOCHY_APPS overrides the install folder; MOCHY_START_MENU overrides the Start
# Menu Programs folder (set to "off" to skip creating the shortcut);
# MOCHY_NO_LAUNCH skips starting Mochy after install.
param(
    [string]$DownloadUrl = ''
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # the progress bar slows downloads a lot
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$defaultUrl = 'https://github.com/mochyai/mochy/releases/latest/download'
$base = if ($DownloadUrl) { $DownloadUrl } elseif ($env:MOCHY_DOWNLOAD_URL) { $env:MOCHY_DOWNLOAD_URL } else { $defaultUrl }
$base = $base.TrimEnd('/', '\')

# A 32-bit PowerShell on 64-bit Windows reports x86 here; the WOW64 variable has the real one.
$cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$arch = switch ($cpu) {
    'AMD64' { 'x64' }
    'ARM64' { 'arm64' }
    default { throw "mochy install: unsupported CPU $cpu" }
}
$file = "Mochy-Desktop-windows-$arch.zip"
$apps = if ($env:MOCHY_APPS) { $env:MOCHY_APPS } else { Join-Path $env:LOCALAPPDATA 'Programs\Mochy' }
$exe = Join-Path $apps 'Mochy.exe'

function Fetch-Asset {
    param([string]$Base, [string]$Name, [string]$Dest)
    if ($Base -match '^https?://') {
        Invoke-WebRequest -UseBasicParsing "$Base/$Name" -OutFile $Dest
        return
    }
    $localBase = $Base
    if ($localBase -match '^file://') {
        $localBase = ([Uri]$localBase).LocalPath
    }
    $src = Join-Path $localBase $Name
    if (-not (Test-Path -LiteralPath $src)) {
        throw "mochy install: $src not found"
    }
    Copy-Item -LiteralPath $src -Destination $Dest -Force
}

function Test-WebView2Installed {
    $guid = '{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
    $keys = @(
        "HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\$guid",
        "HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\$guid",
        "HKCU:\Software\Microsoft\EdgeUpdate\Clients\$guid"
    )
    foreach ($k in $keys) {
        try {
            $pv = (Get-ItemProperty -LiteralPath $k -Name 'pv' -ErrorAction Stop).pv
            if ($pv -and $pv -ne '0.0.0.0') { return $true }
        } catch {
        }
    }
    return $false
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Force $tmp | Out-Null
$running = @()
try {
    $sumsPath = Join-Path $tmp 'SHA256SUMS'
    Fetch-Asset -Base $base -Name 'SHA256SUMS' -Dest $sumsPath
    $sums = Get-Content -LiteralPath $sumsPath

    $findHash = {
        param([string]$target)
        $sums |
            ForEach-Object { $f = -split $_; if ($f.Count -eq 2 -and $f[1].TrimStart('*') -eq $target) { $f[0] } } |
            Select-Object -First 1
    }
    $want = & $findHash $file
    if (-not $want -and $arch -eq 'arm64') {
        $fallback = 'Mochy-Desktop-windows-x64.zip'
        $want = & $findHash $fallback
        if ($want) { $file = $fallback }
    }
    if (-not $want) { throw "mochy install: $file is not available in $base" }

    Write-Host "Downloading $file from $base"
    $zipPath = Join-Path $tmp $file
    Fetch-Asset -Base $base -Name $file -Dest $zipPath
    $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $zipPath).Hash
    if ($got -ne $want) { throw "mochy install: checksum mismatch for $file" }

    $extractDir = Join-Path $tmp 'extract'
    Expand-Archive -LiteralPath $zipPath -DestinationPath $extractDir -Force
    $newExe = Join-Path $extractDir 'Mochy.exe'
    if (-not (Test-Path -LiteralPath $newExe)) {
        throw "mochy install: $file holds no Mochy.exe"
    }

    New-Item -ItemType Directory -Force $apps | Out-Null
    $resolvedExe = [IO.Path]::GetFullPath($exe)
    $running = @(Get-Process -Name 'Mochy' -ErrorAction SilentlyContinue | Where-Object {
        try { [IO.Path]::GetFullPath($_.Path) -eq $resolvedExe } catch { $true }
    })

    # A running exe cannot be overwritten, but it can be renamed out of the way.
    # Clean up any prior backups no longer locked, and use a unique name so
    # repeated upgrades while Mochy is running never collide on a locked backup.
    Get-ChildItem -LiteralPath $apps -Filter 'Mochy.exe.old*' -ErrorAction SilentlyContinue |
        Remove-Item -Force -ErrorAction SilentlyContinue
    $oldExe = "$exe.old.$PID"
    $movedOld = $false
    if (Test-Path -LiteralPath $exe) {
        Move-Item -LiteralPath $exe -Destination $oldExe -Force
        $movedOld = $true
    }
    try {
        Move-Item -LiteralPath $newExe -Destination $exe -Force
    } catch {
        if ($movedOld -and -not (Test-Path -LiteralPath $exe) -and (Test-Path -LiteralPath $oldExe)) {
            Move-Item -LiteralPath $oldExe -Destination $exe -Force -ErrorAction SilentlyContinue
        }
        throw
    }
    Remove-Item -LiteralPath $oldExe -Force -ErrorAction SilentlyContinue
} finally {
    Remove-Item -Recurse -Force -LiteralPath $tmp -ErrorAction SilentlyContinue
}

$startMenu = if ($env:MOCHY_START_MENU) { $env:MOCHY_START_MENU } else { [Environment]::GetFolderPath('Programs') }
if ($startMenu -and $startMenu -ne 'off') {
    New-Item -ItemType Directory -Force $startMenu | Out-Null
    $lnkPath = Join-Path $startMenu 'Mochy.lnk'
    $shell = New-Object -ComObject WScript.Shell
    $sc = $shell.CreateShortcut($lnkPath)
    $sc.TargetPath = $exe
    $sc.WorkingDirectory = $apps
    $sc.IconLocation = "$exe,0"
    $sc.Description = 'Mochy'
    $sc.Save()
}

if (-not (Test-WebView2Installed)) {
    Write-Warning 'Microsoft Edge WebView2 Runtime was not detected. Install the Evergreen WebView2 Runtime from https://developer.microsoft.com/en-us/microsoft-edge/webview2/ before opening Mochy.'
}

Write-Host "Installed $exe"
if ($running.Count -gt 0) {
    Write-Host 'Mochy is running; quit it and open it again to use this version.'
} elseif (-not $env:MOCHY_NO_LAUNCH) {
    Start-Process -FilePath $exe
}
