# Installs the Lemmego CLI on Windows.
#
#   irm https://get.lemmego.org/ps1 | iex
#
# The version is resolved from the latest GitHub release, so this script does
# not need editing when a new version ships. Override it to pin:
#
#   $env:LEMMEGO_VERSION = "v0.19.5"
#   $env:LEMMEGO_INSTALL_DIR = "$env:LOCALAPPDATA\Programs\Lemmego\bin"

$ErrorActionPreference = "Stop"

$repo = "lemmego/lemmego"
$installDir = if ($env:LEMMEGO_INSTALL_DIR) { $env:LEMMEGO_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "Programs\Lemmego\bin" }
$toolsRoot = if ($env:LEMMEGO_TOOLS_DIR) { $env:LEMMEGO_TOOLS_DIR } else { Join-Path $env:LOCALAPPDATA "Lemmego\tools" }
$toolsBin = Join-Path $toolsRoot "bin"
$destination = Join-Path $installDir "lemmego.exe"

# Resolve the architecture of the process' host, not the shell.
$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    "AMD64" { "amd64" }
    "ARM64" { "arm64" }
    "x86"   { if ($env:PROCESSOR_ARCHITEW6432 -eq "ARM64") { "arm64" } else { "amd64" } }
    default { $null }
}
if (-not $arch) {
    Write-Error "Unsupported architecture: $env:PROCESSOR_ARCHITECTURE"
    exit 1
}

function Confirm-InstallTool([string]$name) {
    if ($env:LEMMEGO_INSTALL_MISSING_TOOLS -eq "1") { return $true }
    $answer = Read-Host "$name is required for Lemmego development. Install the latest version? [y/N]"
    return $answer -match '^(?i:y|yes)$'
}

function Add-UserPath([string[]]$paths) {
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $entries = @($userPath -split ';' | Where-Object { $_ })
    foreach ($path in $paths) {
        $fullPath = [System.IO.Path]::GetFullPath($path)
        if (-not ($entries | Where-Object { $_.TrimEnd('\\') -ieq $fullPath.TrimEnd('\\') })) {
            $entries += $fullPath
        }
        if (-not (($env:Path -split ';') | Where-Object { $_.TrimEnd('\\') -ieq $fullPath.TrimEnd('\\') })) {
            $env:Path = "$fullPath;$env:Path"
        }
    }
    [Environment]::SetEnvironmentVariable("Path", ($entries -join ';'), "User")
}

New-Item -ItemType Directory -Path $toolsRoot, $toolsBin -Force | Out-Null

$goCommand = Get-Command go -ErrorAction SilentlyContinue
$goSupported = $false
if ($goCommand) {
    $goVersionText = (& go env GOVERSION 2>$null | Select-Object -First 1)
    if ($goVersionText -match '^go1\.(\d+)') { $goSupported = [int]$Matches[1] -ge 27 }
}

if (-not $goSupported) {
    if (Confirm-InstallTool "Go") {
        Write-Host "Finding the latest stable Go release"
        $goRelease = (Invoke-RestMethod -Uri "https://go.dev/dl/?mode=json" -UseBasicParsing |
            Where-Object { $_.stable } | Select-Object -First 1)
        $goFile = $goRelease.files | Where-Object {
            $_.os -eq "windows" -and $_.arch -eq $arch -and $_.kind -eq "archive"
        } | Select-Object -First 1
        if (-not $goFile) { throw "No Go archive is available for Windows $arch." }

        $goArchive = Join-Path ([IO.Path]::GetTempPath()) $goFile.filename
        $goStage = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
        try {
            Invoke-WebRequest -Uri "https://go.dev/dl/$($goFile.filename)" -OutFile $goArchive -UseBasicParsing
            $actual = (Get-FileHash -Path $goArchive -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actual -ne $goFile.sha256.ToLowerInvariant()) { throw "SHA-256 checksum mismatch for $($goFile.filename)." }
            New-Item -ItemType Directory -Path $goStage -Force | Out-Null
            Expand-Archive -Path $goArchive -DestinationPath $goStage -Force
            $goDir = Join-Path $toolsRoot "go"
            if (Test-Path $goDir) { Remove-Item $goDir -Recurse -Force }
            Move-Item -Path (Join-Path $goStage "go") -Destination $goDir
            $env:Path = "$(Join-Path $goDir 'bin');$env:Path"
            $goSupported = $true
            Write-Host "Installed $($goRelease.version) in $goDir"
        } finally {
            Remove-Item $goArchive, $goStage -Recurse -Force -ErrorAction SilentlyContinue
        }
    } elseif ($goCommand) {
        Write-Host "Go $goVersionText is older than 1.27; keep it or install a newer version manually."
    } else {
        Write-Host "Skipping Go installation. Air cannot be installed without Go 1.27 or newer."
    }
}

if (-not (Get-Command node -ErrorAction SilentlyContinue)) {
    if (Confirm-InstallTool "Node.js") {
        Write-Host "Finding the latest stable Node.js release"
        $nodeRelease = (Invoke-RestMethod -Uri "https://nodejs.org/dist/index.json" -UseBasicParsing |
            Where-Object { $_.version -match '^v\d+\.\d+\.\d+$' } | Select-Object -First 1)
        $nodePlatform = if ($arch -eq "arm64") { "win-arm64" } else { "win-x64" }
        $nodeAsset = "node-$($nodeRelease.version)-$nodePlatform.zip"
        $nodeBase = "https://nodejs.org/dist/$($nodeRelease.version)"
        $nodeArchive = Join-Path ([IO.Path]::GetTempPath()) $nodeAsset
        $nodeStage = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
        try {
            $checksums = (Invoke-WebRequest -Uri "$nodeBase/SHASUMS256.txt" -UseBasicParsing).Content
            $checksumLine = $checksums -split "`n" | Where-Object { $_ -match "\s+$([regex]::Escape($nodeAsset))\s*$" } | Select-Object -First 1
            if (-not $checksumLine) { throw "No checksum is published for $nodeAsset." }
            $expected = ($checksumLine -split '\s+')[0]
            Invoke-WebRequest -Uri "$nodeBase/$nodeAsset" -OutFile $nodeArchive -UseBasicParsing
            $actual = (Get-FileHash -Path $nodeArchive -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actual -ne $expected.ToLowerInvariant()) { throw "SHA-256 checksum mismatch for $nodeAsset." }
            New-Item -ItemType Directory -Path $nodeStage -Force | Out-Null
            Expand-Archive -Path $nodeArchive -DestinationPath $nodeStage -Force
            $nodeDir = Join-Path $toolsRoot "node"
            if (Test-Path $nodeDir) { Remove-Item $nodeDir -Recurse -Force }
            $nodeExtracted = Get-ChildItem -Path $nodeStage -Directory | Select-Object -First 1
            Move-Item -Path $nodeExtracted.FullName -Destination $nodeDir
            $env:Path = "$nodeDir;$env:Path"
            Write-Host "Installed Node.js $($nodeRelease.version) in $nodeDir"
        } finally {
            Remove-Item $nodeArchive, $nodeStage -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
}

if (-not (Get-Command air -ErrorAction SilentlyContinue)) {
    if ($goSupported) {
        if (Confirm-InstallTool "Air") {
            Write-Host "Installing the latest Air release with Go"
            $env:GOBIN = $toolsBin
            & go install github.com/air-verse/air@latest
            if ($LASTEXITCODE -ne 0) { throw "Air installation failed with exit code $LASTEXITCODE." }
            $env:Path = "$toolsBin;$env:Path"
        }
    } else {
        Write-Host "Skipping Air installation because Go 1.27 or newer is not available."
    }
}

Add-UserPath @($installDir, $toolsBin, (Join-Path $toolsRoot "go\bin"), (Join-Path $toolsRoot "node"))

$version = $env:LEMMEGO_VERSION
if (-not $version) {
    try {
        $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -UseBasicParsing
        $version = $release.tag_name
    } catch {
        Write-Error "Could not determine the latest version. Set `$env:LEMMEGO_VERSION to install a specific one."
        exit 1
    }
}

$asset = "lemmego-$version-windows-$arch.exe"
$baseUrl = "https://github.com/$repo/releases/download/$version"
$tempFile = Join-Path ([System.IO.Path]::GetTempPath()) $asset

Write-Host "Downloading $asset"
try {
    Invoke-WebRequest -Uri "$baseUrl/$asset" -OutFile $tempFile -UseBasicParsing
} catch {
    Write-Error "Download failed: $baseUrl/$asset"
    exit 1
}

# Verify against the checksum published alongside the binary.
try {
    $expected = (Invoke-WebRequest -Uri "$baseUrl/$asset.md5" -UseBasicParsing).Content.Trim()
    $actual = (Get-FileHash -Path $tempFile -Algorithm MD5).Hash.ToLower()
    if ($actual -ne $expected.ToLower()) {
        Remove-Item $tempFile -Force -ErrorAction SilentlyContinue
        Write-Error "Checksum mismatch for $asset`n  expected $expected`n  actual   $actual"
        exit 1
    }
} catch [System.Net.WebException] {
    Write-Host "No checksum published for $asset; skipping verification."
}

Write-Host "Installing to $destination"
try {
    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
    # Force overwrites an existing binary. The previous version of this script
    # skipped the move when the file already existed, so re-running it never
    # upgraded an installation.
    Move-Item -Path $tempFile -Destination $destination -Force
} catch {
    Remove-Item $tempFile -Force -ErrorAction SilentlyContinue
    Write-Error "Failed to write $destination. Run this from an elevated prompt, or set `$env:LEMMEGO_INSTALL_DIR to a directory you own."
    exit 1
}

Write-Host "Installation completed."
& $destination --version
