param()
$ErrorActionPreference = 'Stop'
$installer = Join-Path $PSScriptRoot 'install.ps1'
$source = Get-Content -LiteralPath $installer -Raw
$tokens = $null
$parseErrors = $null
[Management.Automation.Language.Parser]::ParseFile($installer, [ref]$tokens, [ref]$parseErrors) | Out-Null
if ($parseErrors.Count -ne 0) { throw "install.ps1 parse errors: $($parseErrors -join '; ')" }

function Assert-True {
    param([bool]$Condition, [string]$Message)
    if (-not $Condition) { throw $Message }
}

Assert-True ($source.Contains('$handler.AllowAutoRedirect = $false')) 'installer must inspect redirects itself'
$schemeCheck = $source.IndexOf("if (`$next.Scheme -cne 'https')")
$follow = $source.IndexOf('$current = $next')
$rename = $source.IndexOf('Move-Item -LiteralPath $target -Destination $previous')
$track = $source.IndexOf('$installed += $name')
$copy = $source.IndexOf('Copy-Item -LiteralPath (Join-Path $unpack $name) -Destination $target')
$exitCheck = $source.IndexOf('if ($LASTEXITCODE -ne 0)')
$versionCheck = $source.IndexOf('$report.version -cne $Version')
$finallyGuard = $source.IndexOf('if (-not $committed)')
$restore = $source.IndexOf('Move-Item -LiteralPath $previous -Destination $target')
Assert-True ($schemeCheck -ge 0 -and $follow -gt $schemeCheck) 'installer must reject non-HTTPS redirects before following Location'
Assert-True ($rename -ge 0 -and $copy -gt $rename) 'installer must rename every old executable before copying replacements'
Assert-True ($track -ge 0 -and $copy -gt $track) 'installer must track a replacement before copying can leave a partial destination'
Assert-True ($exitCheck -ge 0 -and $versionCheck -gt $exitCheck) 'installer must reject failed or wrong-version replacement binaries'
Assert-True ($finallyGuard -ge 0 -and $restore -gt $finallyGuard) 'installer must restore backups from a finally guard'

if ([Environment]::OSVersion.Platform -ne 'Win32NT') {
    Write-Output 'PASS: install.ps1 parses and its transaction/redirect guards are present; Windows behavior skipped on this host'
    exit 0
}
if ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne 'X64') { throw 'Windows behavior harness requires amd64' }
if ($null -eq (Get-Command go -ErrorAction SilentlyContinue)) { throw 'Windows behavior harness requires go to build fake executables' }

$root = Join-Path ([IO.Path]::GetTempPath()) ("peer-install-test-" + [guid]::NewGuid().ToString())
$artifacts = Join-Path $root 'artifacts'
$payload = Join-Path $root 'payload'
$destination = Join-Path $root 'destination'
$build = Join-Path $root 'build'
New-Item -ItemType Directory -Path $artifacts, $payload, $build | Out-Null

function New-FakePeer {
    param([string]$Version, [string]$Commit = 'fixture', [int]$ExitCode = 0, [string]$Output)
    $goSource = @'
package main

import (
    "fmt"
    "os"
    "time"
)

func main() {
    if len(os.Args) > 1 && os.Args[1] == "hold" {
        time.Sleep(2 * time.Minute)
        return
    }
    fmt.Println("{\"stamped\":true,\"version\":\"VERSION\",\"commit\":\"COMMIT\",\"dirty\":false,\"release\":true,\"goos\":\"windows\",\"goarch\":\"amd64\",\"go_version\":\"fixture\",\"module\":\"github.com/peerrobots/peerrobots/cmd/peer\"}")
    if EXITCODE != 0 {
        os.Exit(EXITCODE)
    }
}
'@
    $goSource = $goSource.Replace('VERSION', $Version)
    $goSource = $goSource.Replace('COMMIT', $Commit)
    $goSource = $goSource.Replace('EXITCODE', $ExitCode.ToString([Globalization.CultureInfo]::InvariantCulture))
    $sourcePath = Join-Path $build ("fixture-" + [guid]::NewGuid().ToString() + '.go')
    Set-Content -LiteralPath $sourcePath -Value $goSource -Encoding utf8
    & go build -o $Output $sourcePath
    if ($LASTEXITCODE -ne 0) { throw "go build failed with code $LASTEXITCODE" }
}

function New-Artifact {
    param([string]$Peer, [string]$Setup)
    if (Test-Path -LiteralPath $payload) { Remove-Item -LiteralPath $payload -Recurse -Force }
    New-Item -ItemType Directory -Path $payload | Out-Null
    Copy-Item -LiteralPath $Peer -Destination (Join-Path $payload 'peer.exe')
    Copy-Item -LiteralPath $Setup -Destination (Join-Path $payload 'peer-setup.exe')
    $artifact = Join-Path $artifacts 'peer_v9.8.7_windows_amd64.zip'
    if (Test-Path -LiteralPath $artifact) { Remove-Item -LiteralPath $artifact -Force }
    Compress-Archive -Path (Join-Path $payload '*') -DestinationPath $artifact
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $artifact).Hash.ToLowerInvariant()
    Set-Content -LiteralPath (Join-Path $artifacts 'SHA256SUMS') -Value "$hash  peer_v9.8.7_windows_amd64.zip" -Encoding ascii
}

$good = Join-Path $build 'good.exe'
$replacement = Join-Path $build 'replacement.exe'
$wrong = Join-Path $build 'wrong.exe'
$nonzero = Join-Path $build 'nonzero.exe'
$processes = @()
try {
    New-FakePeer -Version 'v9.8.7' -Commit 'installed' -Output $good
    New-FakePeer -Version 'v9.8.7' -Commit 'replacement' -Output $replacement
    New-FakePeer -Version 'v0.0.1' -Commit 'wrong' -Output $wrong
    New-FakePeer -Version 'v9.8.7' -Commit 'nonzero' -ExitCode 17 -Output $nonzero
    New-Artifact -Peer $good -Setup $good
    foreach ($taken in @('peer.exe', 'peer.exe.prev', 'peer-setup.exe', 'peer-setup.exe.prev')) {
        $occupied = Join-Path $root ("occupied-" + $taken)
        New-Item -ItemType Directory -Path $occupied | Out-Null
        Set-Content -LiteralPath (Join-Path $occupied $taken) -Value 'another program' -Encoding ascii
        $failure = ''
        try { & $installer -Version 'v9.8.7' -Base $artifacts -Destination $occupied | Out-Null }
        catch { $failure = $_.Exception.Message }
        Assert-True ($failure.Contains('is another program')) "installer did not refuse an unrelated $taken"
        Assert-True ((@(Get-ChildItem -LiteralPath $occupied -Name) -join '|') -ceq $taken) "refusing an unrelated $taken still changed the folder"
        Assert-True ((Get-Content -LiteralPath (Join-Path $occupied $taken) -Raw).Trim() -ceq 'another program') "installer changed an unrelated $taken"
    }
    & $installer -Version 'v9.8.7' -Base $artifacts -Destination $destination | Out-Null
    Assert-True ((Test-Path -LiteralPath (Join-Path $destination 'peer.exe')) -and (Test-Path -LiteralPath (Join-Path $destination 'peer-setup.exe'))) 'fresh install did not write both executables'

    foreach ($name in @('peer.exe', 'peer-setup.exe')) {
        $processes += Start-Process -FilePath (Join-Path $destination $name) -ArgumentList 'hold' -PassThru
    }
    Start-Sleep -Milliseconds 500
    $upgradeText = (& $installer -Version 'v9.8.7' -Base $artifacts -Destination $destination 3>&1 | Out-String)
    $heldBackups = @()
    foreach ($name in @('peer.exe', 'peer-setup.exe')) {
        if (Test-Path -LiteralPath (Join-Path $destination "$name.prev")) { $heldBackups += $name }
        Assert-True (Test-Path -LiteralPath (Join-Path $destination $name)) "upgrade did not install the new $name"
    }
    foreach ($process in $processes) {
        $process.Refresh()
        Assert-True (-not $process.HasExited) 'upgrade terminated a process that was running the previous executable'
    }
    if ($heldBackups.Count -gt 0) { Assert-True ($upgradeText.Contains('could not delete backup')) 'successful upgrade did not report a retained backup' }

    foreach ($process in $processes) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue }
    foreach ($process in $processes) { Wait-Process -Id $process.Id -ErrorAction SilentlyContinue }
    $processes = @()
    foreach ($name in @('peer.exe', 'peer-setup.exe')) {
        $previous = Join-Path $destination "$name.prev"
        if (Test-Path -LiteralPath $previous) { Remove-Item -LiteralPath $previous -Force }
    }

    $before = @{}
    foreach ($name in @('peer.exe', 'peer-setup.exe')) { $before[$name] = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $destination $name)).Hash }
    New-Artifact -Peer $replacement -Setup $wrong
    $failed = $false
    try { & $installer -Version 'v9.8.7' -Base $artifacts -Destination $destination | Out-Null }
    catch { $failed = $true }
    Assert-True $failed 'installer accepted a replacement whose setup binary reported the wrong version'
    foreach ($name in @('peer.exe', 'peer-setup.exe')) {
        Assert-True ((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $destination $name)).Hash -ceq $before[$name]) "rollback did not restore $name"
        Assert-True (-not (Test-Path -LiteralPath (Join-Path $destination "$name.prev"))) "rollback left $name.prev instead of restoring it"
    }

    New-Artifact -Peer $replacement -Setup $nonzero
    $failed = $false
    try { & $installer -Version 'v9.8.7' -Base $artifacts -Destination $destination | Out-Null }
    catch { $failed = $true }
    Assert-True $failed 'installer accepted a replacement that reported a release but exited nonzero'
    foreach ($name in @('peer.exe', 'peer-setup.exe')) {
        Assert-True ((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $destination $name)).Hash -ceq $before[$name]) "nonzero-exit rollback did not restore $name"
        Assert-True (-not (Test-Path -LiteralPath (Join-Path $destination "$name.prev"))) "nonzero-exit rollback left $name.prev instead of restoring it"
    }
    Write-Output 'PASS: Windows install, unrelated-program refusal, running-executable upgrade, retained-backup warning, and wrong-version/nonzero-exit rollback'
} finally {
    foreach ($process in $processes) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue }
    foreach ($process in $processes) { Wait-Process -Id $process.Id -ErrorAction SilentlyContinue }
    if (Test-Path -LiteralPath $root) { Remove-Item -LiteralPath $root -Recurse -Force }
}
