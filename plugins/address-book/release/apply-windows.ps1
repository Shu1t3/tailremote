#requires -Version 7.0
#requires -RunAsAdministrator
# Private helper. trbook-update checks signature, sequence and ZIP digest first.
param(
    [Parameter(Mandatory,Position=0)][string]$Archive,
    [Parameter(Mandatory,Position=1)][string]$Installation
)
$ErrorActionPreference = 'Stop'
if (!$IsWindows -or ![IO.Path]::IsPathFullyQualified($Archive) -or ![IO.Path]::IsPathFullyQualified($Installation)) {
    throw 'Absolute Windows paths required.'
}
$root = [IO.Path]::GetFullPath($Installation).TrimEnd('\')
$programs = [Environment]::GetFolderPath('ProgramFiles')
if (!$root.StartsWith("$programs\", [StringComparison]::OrdinalIgnoreCase) -or
    [IO.Path]::GetFileName($root) -ne 'TailRemote' -or
    $PSCommandPath.StartsWith("$root\", [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Expected a separate updater and a TailRemote installation under Program Files.'
}
$parent = [IO.Path]::GetDirectoryName($root)
$exe = Join-Path $root 'TailRemote.exe'
$required = @('TailRemote.exe','tailremote.com','trbook.dll','trbook-admin.exe','trbook-update.exe',
    'apply-windows.ps1','Web/index.html','Web/app.js','Web/session.js','Web/style.css')
for ($p = $root; $p -ne $programs; $p = [IO.Path]::GetDirectoryName($p)) {
    if ((Get-Item -LiteralPath $p).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unsafe install path' }
}

function Assert-BookPackage([string]$Directory) {
    $manifest = Get-Content -LiteralPath "$Directory\SHA256SUMS"
    $seen = @{}
    foreach ($line in $manifest) {
        if ($line -notmatch '^([a-fA-F0-9]{64})  ([a-zA-Z0-9_.\-/]+)$') { throw 'Invalid checksum manifest' }
        $digest,$relative = $Matches[1],$Matches[2]
        if ($relative.StartsWith('/') -or ($relative.Split('/') -contains '..') -or $seen.ContainsKey($relative)) {
            throw 'Invalid package path'
        }
        $seen[$relative] = $true
        if ((Get-FileHash -LiteralPath "$Directory\$relative").Hash -ne $digest) { throw "Checksum mismatch: $relative" }
    }
    foreach ($file in $required) {
        if (!$seen.ContainsKey($file)) { throw "Missing $file" }
    }
    foreach ($item in Get-ChildItem -LiteralPath $Directory -Recurse -Force) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected link' }
        $name = [IO.Path]::GetRelativePath($Directory,$item.FullName).Replace('\','/')
        if (!$item.PSIsContainer -and $name -ne 'SHA256SUMS' -and !$seen.ContainsKey($name)) {
            throw "Unexpected file: $name"
        }
    }
}

function Get-BookService {
    $svc = Get-CimInstance Win32_Service -Filter "Name='TailRemote'"
    if (!$svc -or $svc.PathName -ne ('"' + $exe + '" --service') -or $svc.StartName -ne 'LocalSystem') {
        throw 'TailRemote service path or account does not match.'
    }
    return $svc
}

function Test-BookRunning([switch]$RequireIdle) {
    $svc = Get-BookService
    if ($svc.State -ne 'Running') { return $false }
    $processes = @(Get-CimInstance Win32_Process -Filter "Name='TailRemote.exe'")
    $service = @($processes | Where-Object { $_.ProcessId -eq $svc.ProcessId -and $_.ExecutablePath -eq $exe })
    $child = @($processes | Where-Object { $_.ParentProcessId -eq $svc.ProcessId -and $_.ExecutablePath -eq $exe -and $_.CommandLine -eq ('"' + $exe + '" --host') })
    if ($service.Count -ne 1 -or $child.Count -ne 1 -or $processes.Count -ne 2) { return $false }
    $status = & "$root\tailremote.com" status 2>$null
    return ($LASTEXITCODE -eq 0 -and (!$RequireIdle -or $status -contains 'Sessions: none'))
}

function Stop-BookService {
    if ((Get-BookService).State -ne 'Stopped') { Stop-Service -Name TailRemote -ErrorAction Stop }
    if ((Get-BookService).State -ne 'Stopped' -or (Get-CimInstance Win32_Process -Filter "Name='TailRemote.exe'")) {
        throw 'Host still active. No process will be killed.'
    }
}

function Start-BookService {
    if ((Get-BookService).State -eq 'Stopped') { Start-Service -Name TailRemote }
    for ($i = 0; $i -lt 15; $i++) {
        Start-Sleep -Seconds 2
        if (Test-BookRunning) { return }
    }
    throw 'Service or local status check failed.'
}

$id = [guid]::NewGuid().ToString('N')
$stage = Join-Path $parent "stage-$id"
$backup = Join-Path $parent "previous-$id"
$swapped = $false
$installed = $false
Assert-BookPackage $root
[IO.Compression.ZipFile]::ExtractToDirectory($Archive, $stage)
try {
    if (@(Get-ChildItem -LiteralPath $stage -Force).Count -ne 1) { throw 'Invalid archive root' }
    Assert-BookPackage "$stage\TailRemote"
    if (!(Test-BookRunning -RequireIdle)) { throw 'Need only an idle, running TailRemote service and its host. Close the panel.' }
    try {
        Stop-BookService
        [IO.Directory]::Move($root,$backup)
        $swapped = $true
        [IO.Directory]::Move("$stage\TailRemote",$root)
        $installed = $true
        Start-BookService
        Write-Output "Previous installation: $backup"
    } catch {
        if ($installed) {
            Stop-BookService
            [IO.Directory]::Move($root,(Join-Path $parent "failed-$id"))
        }
        if ($swapped) { [IO.Directory]::Move($backup,$root) }
        Start-BookService
        throw
    }
} finally {
    Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
}
