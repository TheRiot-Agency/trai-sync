# Installs TRAi Sync (trai-sync) on Windows for the current user. No administrator rights.
#   irm https://github.com/TheRiot-Agency/trai-sync/releases/latest/download/install.ps1 | iex
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'TheRiot-Agency/trai-sync'
$base = "https://github.com/$repo/releases/latest/download"

if (-not [Environment]::Is64BitOperatingSystem) { throw 'TRAi Sync needs 64-bit Windows.' }
$arch = 'amd64'
if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { $arch = 'arm64' }
$name = "trai-sync-windows-$arch.exe"

$dir = Join-Path $env:LOCALAPPDATA 'Programs\trai-sync'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$tmp = Join-Path $dir 'trai-sync.download'
$sums = Join-Path $dir 'SHA256SUMS'

Write-Host "Downloading $name ..."
Invoke-WebRequest -UseBasicParsing -Uri "$base/$name" -OutFile $tmp
Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums

$want = $null
foreach ($line in Get-Content $sums) {
    $parts = $line -split '\s+'
    if ($parts.Count -ge 2 -and $parts[1] -eq $name) { $want = $parts[0].ToLower() }
}
$got = (Get-FileHash -Algorithm SHA256 -Path $tmp).Hash.ToLower()
Remove-Item $sums -Force
if (-not $want -or $want -ne $got) {
    Remove-Item $tmp -Force
    throw 'The download is not correct (check sum). Nothing was installed.'
}

$exe = Join-Path $dir 'trai-sync.exe'
Move-Item -Force -Path $tmp -Destination $exe

# Read and write the PATH as it is stored, so entries such as %USERPROFILE%\bin stay as they are.
$key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
$userPath = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
if ($key.GetValueNames() -contains 'Path') { $kind = $key.GetValueKind('Path') }
$entries = $userPath -split ';' | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') }
$addPath = $entries -notcontains $dir
if ($addPath) {
    $newPath = if ($userPath) { $userPath.TrimEnd(';') + ";$dir" } else { $dir }
    $key.SetValue('Path', $newPath, $kind)
}
$key.Close()
if ($addPath) {
    # Removing a variable that does not exist changes nothing, but it tells Windows to read the PATH again.
    [Environment]::SetEnvironmentVariable('TRAI_SYNC_REFRESH', $null, 'User')
    Write-Host "Added $dir to your PATH. Open a new PowerShell window before you use TRAi Sync."
}
$env:Path = "$env:Path;$dir"

& $exe version
Write-Host ''
Write-Host 'Installed. Next: get a setup code in TRA Work (My Tasks), then run:'
Write-Host '  trai-sync setup <code>'
