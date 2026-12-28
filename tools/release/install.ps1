# Run a reviewed local copy: no Go toolchain or persistent execution-policy changes required.
param(
    [Parameter(Mandatory=$true)][string]$Version,
    [Parameter(Mandatory=$true)][string]$Base,
    [string]$Product = 'peer',
    [string]$Destination = (Join-Path $env:LOCALAPPDATA 'PeerRobots\bin')
)
$ErrorActionPreference = 'Stop'
if ($Version -cnotmatch '^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$' -or $Product -cnotmatch '^[a-z][a-z0-9-]*$') { throw 'Invalid version or product' }
if ([Environment]::OSVersion.Platform -ne 'Win32NT' -or [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne 'X64') { throw 'Native Windows amd64 required; WSL uses install.sh' }
if ($Destination -notmatch '^(?:[A-Za-z]:[\\/]|\\\\)') { throw 'Destination must be absolute' }
$Destination = [IO.Path]::GetFullPath($Destination)

function Invoke-HttpsDownload {
    param(
        [Parameter(Mandatory=$true)][uri]$Uri,
        [Parameter(Mandatory=$true)][string]$OutFile,
        [int]$MaximumRedirects = 5
    )
    if ($Uri.Scheme -cne 'https') { throw "Download URL must use HTTPS: $Uri" }
    Add-Type -AssemblyName System.Net.Http
    if ($PSVersionTable.PSEdition -eq 'Desktop') {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    }
    $handler = [Net.Http.HttpClientHandler]::new()
    $handler.AllowAutoRedirect = $false
    $client = [Net.Http.HttpClient]::new($handler)
    $cancellation = [Threading.CancellationTokenSource]::new([TimeSpan]::FromMinutes(5))
    try {
        $current = $Uri
        for ($hop = 0; $hop -le $MaximumRedirects; $hop++) {
            $request = $client.GetAsync($current, [Net.Http.HttpCompletionOption]::ResponseHeadersRead, $cancellation.Token)
            $response = $request.GetAwaiter().GetResult()
            try {
                $status = [int]$response.StatusCode
                if (@(301, 302, 303, 307, 308) -contains $status) {
                    if ($hop -eq $MaximumRedirects) { throw "Too many redirects downloading $Uri" }
                    $location = $response.Headers.Location
                    if ($null -eq $location) { throw "Redirect without Location downloading $current" }
                    $next = if ($location.IsAbsoluteUri) { $location } else { [uri]::new($current, $location) }
                    if ($next.Scheme -cne 'https') { throw "Refusing non-HTTPS redirect from $current to $next" }
                    $current = $next
                    continue
                }
                if (-not $response.IsSuccessStatusCode) { throw "HTTP $status $($response.ReasonPhrase) downloading $current" }
                $read = $response.Content.ReadAsStreamAsync()
                $inputStream = $read.GetAwaiter().GetResult()
                $outputStream = [IO.File]::Open($OutFile, [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None)
                try { $inputStream.CopyToAsync($outputStream, 81920, $cancellation.Token).GetAwaiter().GetResult() }
                finally {
                    $outputStream.Dispose()
                    $inputStream.Dispose()
                }
                return
            } finally { $response.Dispose() }
        }
    } finally {
        $cancellation.Dispose()
        $client.Dispose()
        $handler.Dispose()
    }
}

function Test-PeerProgram {
    param([Parameter(Mandatory=$true)][string]$Path)
    # A running peer.exe is still readable when the reader shares every access.
    $stream = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]'ReadWrite, Delete')
    try {
        $reader = [IO.StreamReader]::new($stream, [Text.Encoding]::GetEncoding(28591), $false)
        return $reader.ReadToEnd().Contains('github.com/peerrobots/peerrobots/cmd/peer')
    } finally { $stream.Dispose() }
}

$artifact = "${Product}_${Version}_windows_amd64.zip"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    foreach ($name in @('SHA256SUMS', $artifact)) {
        $target = Join-Path $tmp $name
        if ($Base -match '^https://') {
            Invoke-HttpsDownload -Uri ([uri]("{0}/{1}" -f $Base.TrimEnd('/'), $name)) -OutFile $target
        } elseif ($Base -match '://') { throw 'Only HTTPS or a local artifact directory supported' }
        else { Copy-Item -LiteralPath (Join-Path $Base $name) -Destination $target }
    }
    $lines = @(Get-Content -LiteralPath (Join-Path $tmp 'SHA256SUMS') | Where-Object { $_ -cmatch ('^[a-f0-9]{64}  ' + [regex]::Escape($artifact) + '$') })
    if ($lines.Count -ne 1) { throw 'Missing, duplicate, or malformed checksum' }
    $expected = $lines[0].Substring(0,64)
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $artifact)).Hash.ToLowerInvariant() -cne $expected) { throw 'Checksum mismatch; nothing installed' }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead((Join-Path $tmp $artifact))
    try {
        $names = @($zip.Entries | ForEach-Object { $_.FullName } | Sort-Object)
        $wanted = @("$Product.exe", "$Product-setup.exe")
        if (($names -join '|') -cne (($wanted | Sort-Object) -join '|')) { throw 'Unexpected archive members' }
    } finally { $zip.Dispose() }
    $unpack = Join-Path $tmp 'unpack'
    [IO.Compression.ZipFile]::ExtractToDirectory((Join-Path $tmp $artifact), $unpack)
    New-Item -ItemType Directory -Force -Path $Destination | Out-Null
    foreach ($name in $wanted) {
        $target = Join-Path $Destination $name
        $previous = "$target.prev"
        foreach ($path in @($target, $previous)) {
            if (Test-Path -LiteralPath $path) {
                $item = Get-Item -LiteralPath $path -Force
                if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Expected a regular file or absent path at $path" }
                if (-not (Test-PeerProgram -Path $path)) { throw "$path is another program; move it, or choose another -Destination. Nothing was installed" }
            }
        }
    }
    foreach ($name in $wanted) {
        $previous = "$(Join-Path $Destination $name).prev"
        if (Test-Path -LiteralPath $previous) {
            try { Remove-Item -LiteralPath $previous -Force }
            catch { throw "Cannot prepare rollback backup $previous; stop the process still using it and retry" }
        }
    }

    $backedUp = @()
    $installed = @()
    $committed = $false
    $installFailure = $null
    try {
        foreach ($name in $wanted) {
            $target = Join-Path $Destination $name
            if (Test-Path -LiteralPath $target) {
                $previous = "$target.prev"
                $backedUp += $name
                Move-Item -LiteralPath $target -Destination $previous
            }
        }
        foreach ($name in $wanted) {
            $target = Join-Path $Destination $name
            $installed += $name
            Copy-Item -LiteralPath (Join-Path $unpack $name) -Destination $target
        }
        foreach ($name in $wanted) {
            $target = Join-Path $Destination $name
            $versionOutput = @(& $target '--version' '--json')
            if ($LASTEXITCODE -ne 0) { throw "$name --version --json exited with code $LASTEXITCODE" }
            try { $report = ($versionOutput -join [Environment]::NewLine) | ConvertFrom-Json }
            catch { throw "$name --version --json did not return valid JSON" }
            if (-not $report.stamped -or -not $report.release -or $report.dirty -or $report.version -cne $Version) { throw "$name did not verify as clean release $Version" }
        }
        $committed = $true
    } catch {
        $installFailure = $_
        throw
    } finally {
        if (-not $committed) {
            $rollbackFailures = @()
            foreach ($name in $installed) {
                $target = Join-Path $Destination $name
                try { if (Test-Path -LiteralPath $target) { Remove-Item -LiteralPath $target -Force } }
                catch { $rollbackFailures += "remove ${target}: $($_.Exception.Message)" }
            }
            foreach ($name in $backedUp) {
                $target = Join-Path $Destination $name
                $previous = "$target.prev"
                try { if (Test-Path -LiteralPath $previous) { Move-Item -LiteralPath $previous -Destination $target } }
                catch { $rollbackFailures += "restore ${target}: $($_.Exception.Message)" }
            }
            if ($rollbackFailures.Count -gt 0) {
                if ($null -ne $installFailure) { throw "Install failed: $($installFailure.Exception.Message). Rollback also failed: $($rollbackFailures -join '; ')" }
                throw "Install interrupted. Rollback also failed: $($rollbackFailures -join '; ')"
            }
        }
    }

    foreach ($name in $backedUp) {
        $previous = "$(Join-Path $Destination $name).prev"
        try { Remove-Item -LiteralPath $previous -Force }
        catch { Write-Warning "Installed $Version, but could not delete backup $previous; it may still be in use, so remove it after the old process exits" }
    }
    Write-Output "Installed unsigned binaries in $Destination"
    Write-Output "To use roles with secrets: none, run once: & '$(Join-Path $Destination "$Product-setup.exe")' windows"
    Write-Output "Use this absolute MCP command in GUI config: $(Join-Path $Destination "$Product.exe")"
} finally { Remove-Item -LiteralPath $tmp -Recurse -Force }
