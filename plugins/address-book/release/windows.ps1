#requires -Version 7.0
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version,
    [string]$OutputDir = (Join-Path $PSScriptRoot '../../../dist')
)
$ErrorActionPreference = 'Stop'
if (!$IsWindows -or [Runtime.InteropServices.RuntimeInformation]::ProcessArchitecture -ne 'X64') {
    throw 'Run this script under x64 PowerShell on Windows.'
}
$root = (Resolve-Path "$PSScriptRoot/../../..").Path
$work = New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString('N')))
$base = "TailRemote-Book-$Version-windows-x64"
Push-Location $root
try {
    New-Item -ItemType Directory -Force $OutputDir | Out-Null
    $zip = Join-Path (Resolve-Path $OutputDir).Path "$base.zip"
    if ((Test-Path $zip) -or (Test-Path "$zip.sha256") -or (Test-Path "$zip.pilot.*")) { throw "Output exists: $zip" }
    foreach ($enabled in @($false, $true)) {
        $out = & ./windows/build.ps1 -Version $Version -Cache "$work/build-$enabled" -AddressBook:$enabled -UnitTests -HttpTests | Select-Object -Last 1
        if (!$out -or !(Test-Path "$out/TailRemote.exe")) { throw "Missing build (AddressBook=$enabled)" }
        if ((Test-Path "$out/trbook.dll") -ne $enabled) { throw 'Unexpected runtime configuration' }
        ctest --test-dir (Split-Path $out) -C Release --output-on-failure '--no-tests=error'
        if ($LASTEXITCODE) { throw "CTest failed (AddressBook=$enabled)" }
        python tests/windows/test_http_contract.py --host "$out/tailremote-http-test.exe"
        if ($LASTEXITCODE) { throw "HTTP contract failed (AddressBook=$enabled)" }
    }
    $bundle = New-Item -ItemType Directory -Path "$work/TailRemote"
    foreach ($file in 'TailRemote.exe','tailremote.com','trbook.dll','trbook-admin.exe','trbook-settings.exe','trbook-update.exe','LICENSE','THIRD_PARTY_LICENSES.md','Web') {
        Copy-Item -LiteralPath "$out/$file" -Destination $bundle.FullName -Recurse
    }
    Copy-Item "$PSScriptRoot/apply-windows.ps1" $bundle.FullName
    Copy-Item "$PSScriptRoot/windows.md" "$bundle/README.md"
    Copy-Item "$(go env GOROOT)/LICENSE" "$bundle/LICENSE-Go.txt"
    Push-Location "$PSScriptRoot/../native"
    try {
        $modules = go list -mod=readonly -deps -f '{{with .Module}}{{if and .Version (not .Replace)}}{{.Path}}|{{.Dir}}{{end}}{{end}}' ./bridge ./admin ./update
        if ($LASTEXITCODE -or !$modules) { throw 'Cannot enumerate runtime dependencies' }
        foreach ($module in ($modules | Sort-Object -Unique)) {
            $name,$dir = $module.Split('|',2)
            $file = $name.Replace('/','-')
            Copy-Item -LiteralPath "$dir/LICENSE" -Destination "$bundle/LICENSE-$file.txt"
        }
    } finally { Pop-Location }

    $files = Get-ChildItem $bundle.FullName -File -Recurse | Sort-Object FullName
    $files | ForEach-Object {
        $path = [IO.Path]::GetRelativePath($bundle.FullName, $_.FullName).Replace('\','/')
        "$((Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash)  $path"
    } | Set-Content "$bundle/SHA256SUMS" -Encoding utf8NoBOM
    [IO.Compression.ZipFile]::CreateFromDirectory($bundle.FullName, "$work/$base.zip", 'Optimal', $true)
    Expand-Archive -LiteralPath "$work/$base.zip" -DestinationPath "$work/check"
    $check = "$work/check/TailRemote"
    foreach ($line in Get-Content "$check/SHA256SUMS") {
        $digest,$path = $line -split '  ',2
        if ((Get-FileHash -LiteralPath "$check/$path").Hash -ne $digest) { throw "Checksum mismatch: $path" }
    }
    foreach ($path in 'Web/index.html','Web/app.js','Web/session.js','Web/style.css') {
        if (!(Test-Path "$check/$path" -PathType Leaf)) { throw "Missing viewer asset: $path" }
    }
    # Exercise the exported ABI in a disposable process and empty profile.
    @'
import ctypes, pathlib, sys, tempfile
dll = ctypes.CDLL(str(pathlib.Path(sys.argv[1]).resolve()))
dll.TRBook.argtypes = [ctypes.c_char_p] * 6
dll.TRBook.restype = ctypes.c_void_p
dll.TRBookFree.argtypes = [ctypes.c_void_p]
dll.TRBookFree.restype = None
remote = dll.TRBookRemote
remote.argtypes = [ctypes.c_int32, ctypes.c_int32, ctypes.c_uint64, ctypes.c_void_p,
                   ctypes.c_int32, ctypes.c_int32, ctypes.c_int32]
remote.restype = ctypes.c_int32
if remote(2, 0, 0, None, 0, 0, 0) != 49176 or remote(1, 0, 0, None, 0, 0, 0) != -1:
    raise SystemExit("Incompatible SYSTEM bridge")
with tempfile.TemporaryDirectory() as profile:
    path = profile.encode()
    if remote(2, 1, 0, path, len(path), 1, 0) != -1 or remote(2, 5, 1, None, 0, 0, 0) != -1:
        raise SystemExit("Accepted unregistered host")
    p = dll.TRBook(b"server", profile.encode(), b"", b"", b"", b"")
    if not p or ctypes.string_at(p) != b"":
        raise SystemExit("Unexpected response from trbook.dll")
    dll.TRBookFree(p)
'@ | python - "$check/trbook.dll"
    if ($LASTEXITCODE) { throw 'Runtime verification failed' }
    & "$out/trbook-update.exe" pilot windows-amd64 "$work/$base.zip"
    if ($LASTEXITCODE) { throw 'Pilot signature failed' }
    Copy-Item "$work/$base.zip" $zip
    Copy-Item "$work/$base.zip.pilot.pub" "$zip.pilot.pub"
    Copy-Item "$work/$base.zip.pilot.json" "$zip.pilot.json"
    & "$out/trbook-update.exe" verify-pilot "$zip.pilot.pub" "$zip.pilot.json" windows-amd64
    if ($LASTEXITCODE) { throw 'Pilot verification failed' }
    $sum = "$((Get-FileHash -LiteralPath $zip).Hash)  $base.zip"
    Set-Content -LiteralPath "$zip.sha256" -Value $sum -Encoding ascii
    Write-Output $sum
} finally {
    Pop-Location
    Remove-Item -LiteralPath $work.FullName -Recurse -Force
}
