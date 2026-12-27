# Disposable Windows runner only. Exercise a silent install and an interactive one.
$ErrorActionPreference = 'Stop'
$msi = (Get-Item *.msi).FullName
function Invoke-TestInstaller([string]$action, [string]$ui) {
    $log = Join-Path $env:RUNNER_TEMP "tailremote-$action-$ui.log"
    # Start-Process -Wait also waits for descendants, including the resident tray.
    $r = Start-Process msiexec.exe -ArgumentList "/$action `"$msi`" /$ui /norestart /l*v `"$log`"" -PassThru
    if (!$r.WaitForExit(120000) -or $r.ExitCode) {
        Get-Content $log -Tail 30
        throw "MSI $action $ui failed $($r.ExitCode)"
    }
}

function Get-TrayProcesses {
    Get-CimInstance Win32_Process -Filter "Name='TailRemote.exe'" |
        Where-Object { $_.SessionId -eq (Get-Process -Id $PID).SessionId -and $_.CommandLine -match '--tray\s*$' }
}

Invoke-TestInstaller i qn
foreach ($service in 'TailRemote','TailRemoteUpdate') {
    if ((Get-Service $service).Status -ne 'Running') { throw $service }
}
if (Get-TrayProcesses) { throw 'Silent install launched a tray' }
Invoke-TestInstaller x qn

Invoke-TestInstaller i qr
for ($i = 0; $i -lt 20 -and !(Get-TrayProcesses); ++$i) { Start-Sleep -Milliseconds 500 }
$tray = @(Get-TrayProcesses)
if ($tray.Count -ne 1) {
    Select-String -Path "$env:RUNNER_TEMP/tailremote-i-qr.log" -Pattern 'LaunchTray|UILevel'
    throw "Expected one tray process, found $($tray.Count)"
}
$exe = Join-Path $env:ProgramFiles 'TailRemote\TailRemote.exe'
$second = Start-Process $exe -ArgumentList '--tray' -PassThru
if (!$second.WaitForExit(15000) -or $second.ExitCode) { throw 'Duplicate tray did not exit' }
if (@(Get-TrayProcesses).Count -ne 1) { throw 'Unexpected tray count' }
$proc = Get-Process -Id $tray[0].ProcessId
if ($proc.MainWindowHandle -ne 0) { throw 'Tray has a visible main window' }
if (Get-CimInstance Win32_Process -Filter "Name='TailRemote.exe'" |
        Where-Object { $_.CommandLine -match '--panel' }) { throw 'Unexpected panel' }
Stop-Process -Id $proc.Id
Invoke-TestInstaller x qn
