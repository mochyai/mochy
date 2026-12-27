# Installs mochy, then connects this computer to a server.
#   & ([scriptblock]::Create((irm <download-url>/install.ps1))) -Server https://your-server -DownloadUrl <download-url>
# Copy the exact command from your server's Settings → Devices.
# -DownloadUrl is the folder holding this script, the binaries and SHA256SUMS.
param(
    [string]$Server = '',
    [Parameter(Mandatory)][string]$DownloadUrl
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # the progress bar slows downloads a lot
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$base = $DownloadUrl.TrimEnd('/')

# A 32-bit PowerShell on 64-bit Windows reports x86 here; the WOW64 variable has the real one.
$cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$arch = switch ($cpu) {
    'AMD64' { 'x64' }
    'ARM64' { 'arm64' }
    default { throw "mochy install: unsupported CPU $cpu" }
}
$file = "mochy-cli-windows-$arch.exe"
$dir = Join-Path $env:LOCALAPPDATA 'mochy'
$exe = Join-Path $dir 'mochy.exe'

$tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Force $tmp | Out-Null
try {
    $sumsPath = Join-Path $tmp 'SHA256SUMS'
    Invoke-WebRequest -UseBasicParsing "$base/SHA256SUMS" -OutFile $sumsPath
    $sums = Get-Content -LiteralPath $sumsPath
    $findHash = {
        param([string]$target)
        $sums |
            ForEach-Object { $f = -split $_; if ($f.Count -eq 2 -and $f[1].TrimStart('*') -eq $target) { $f[0] } } |
            Select-Object -First 1
    }
    $want = & $findHash $file
    if (-not $want -and $arch -eq 'arm64') {
        $fallback = 'mochy-cli-windows-x64.exe'
        $want = & $findHash $fallback
        if ($want) { $file = $fallback }
    }
    if (-not $want) { throw "mochy install: $file is not available in $base" }

    Write-Host "Downloading $file from $base"
    Invoke-WebRequest -UseBasicParsing "$base/$file" -OutFile (Join-Path $tmp $file)
    $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $file)).Hash
    if ($got -ne $want) { throw "mochy install: checksum mismatch for $file" }

    New-Item -ItemType Directory -Force $dir | Out-Null
    # A running exe cannot be overwritten, but it can be renamed out of the way.
    if (Test-Path $exe) { Move-Item -Force $exe "$exe.old" -ErrorAction SilentlyContinue }
    Move-Item -Force (Join-Path $tmp $file) $exe
    Remove-Item -Force "$exe.old" -ErrorAction SilentlyContinue
    Write-Host "Installed $exe"
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (";$userPath;" -notlike "*;$dir;*") {
    $newPath = if ($userPath) { "$userPath;$dir" } else { $dir }
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    Write-Host "Added $dir to your PATH (new terminals pick it up)"
}
if (";$env:Path;" -notlike "*;$dir;*") { $env:Path += ";$dir" }

# The client was called eino-machine; remove its old install and PATH entry.
$legacy = Join-Path $env:LOCALAPPDATA 'eino-machine'
if (Test-Path $legacy) {
    Remove-Item -Recurse -Force $legacy -ErrorAction SilentlyContinue
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $kept = ($userPath -split ';' | Where-Object { $_ -and $_ -ne $legacy }) -join ';'
    if ($kept -ne $userPath) { [Environment]::SetEnvironmentVariable('Path', $kept, 'User') }
}

if ($Server) { & $exe --server $Server } else { & $exe }
