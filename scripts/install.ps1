[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Url,

    [Parameter(Mandatory = $true)]
    [string]$Token,

    [Parameter(Mandatory = $false)]
    [string]$Name = $env:COMPUTERNAME,

    [Parameter(Mandatory = $false)]
    [string]$Version = "latest"
)

$ErrorActionPreference = "Stop"

$Repo = "TJRedwolf/tokenpulse"
$BinaryName = "tokenpulse-agent"

$RawArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
switch ($RawArch) {
    "x64"   { $Arch = "amd64" }
    "amd64" { $Arch = "amd64" }
    "arm64" { $Arch = "arm64" }
    default { throw "Unsupported architecture: $RawArch (supported: amd64, arm64)" }
}

$Archive = "${BinaryName}_windows_${Arch}.zip"
if ($Version -eq "latest") {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
} else {
    if (-not $Version.StartsWith("v")) {
        $Version = "v$Version"
    }
    $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
}

$TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tokenpulse-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TempDir -Force | Out-Null

try {
    $ZipPath = Join-Path $TempDir $Archive
    Write-Host "Downloading $BinaryName (windows/$Arch, version: $Version)..."
    Invoke-WebRequest -Uri "$BaseUrl/$Archive" -OutFile $ZipPath -UseBasicParsing

    # Verify checksum if checksums.txt is available
    $ChecksumsPath = Join-Path $TempDir "checksums.txt"
    try {
        Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing
        $ExpectedLine = Get-Content $ChecksumsPath | Where-Object { $_ -match "\s$([regex]::Escape($Archive))$" } | Select-Object -First 1
        if ($ExpectedLine) {
            $ExpectedHash = ($ExpectedLine -split "\s+")[0].ToLowerInvariant()
            $ActualHash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($ActualHash -ne $ExpectedHash) {
                throw "Checksum mismatch for $Archive (expected: $ExpectedHash, actual: $ActualHash)"
            }
            Write-Host "Checksum verified."
        }
    } catch {
        if ($_.Exception.Message -like "Checksum mismatch*") {
            throw
        }
        Write-Warning "Could not verify checksums.txt; continuing."
    }

    $ExtractDir = Join-Path $TempDir "extract"
    Expand-Archive -Path $ZipPath -DestinationPath $ExtractDir -Force

    $InstallDir = Join-Path $env:LOCALAPPDATA "Programs\tokenpulse"
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null

    $SourceExe = Join-Path $ExtractDir "${BinaryName}.exe"
    if (-not (Test-Path $SourceExe)) {
        throw "Binary ${BinaryName}.exe not found in archive."
    }

    $TargetExe = Join-Path $InstallDir "${BinaryName}.exe"
    Copy-Item -Path $SourceExe -Destination $TargetExe -Force
    Write-Host "Installed binary to $TargetExe"

    # Write config.yaml
    $ConfigDir = Join-Path $HOME ".config\tokenpulse"
    New-Item -ItemType Directory -Path $ConfigDir -Force | Out-Null
    $ConfigFile = Join-Path $ConfigDir "config.yaml"

    $ConfigContent = @"
hub_url: "$Url"
device_token: "$Token"
device_name: "$Name"
"@
    Set-Content -Path $ConfigFile -Value $ConfigContent -Encoding UTF8
    Write-Host "Wrote configuration to $ConfigFile"

    # Register Scheduled Task to run at logon
    $TaskName = "TokenPulseAgent"
    $Action = New-ScheduledTaskAction -Execute $TargetExe -Argument "run --config `"$ConfigFile`""
    $Trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
    $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)

    Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger -Settings $Settings -Force | Out-Null
    Start-ScheduledTask -TaskName $TaskName
    Write-Host "Registered and started Scheduled Task: $TaskName"
    Write-Host "TokenPulse Agent installation complete."
}
finally {
    if (Test-Path $TempDir) {
        Remove-Item -Path $TempDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
