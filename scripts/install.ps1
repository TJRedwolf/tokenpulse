[CmdletBinding()]
param(
    [Parameter(Mandatory = $false)]
    [string]$Url = "",

    [Parameter(Mandatory = $false)]
    [string]$Token = "",

    [Parameter(Mandatory = $false)]
    [string]$Name = $env:COMPUTERNAME,

    [Parameter(Mandatory = $false)]
    [string]$Version = "latest"
)

function Get-TokenPulseArch {
    $raw = $env:PROCESSOR_ARCHITECTURE
    if ([string]::IsNullOrWhiteSpace($raw)) {
        $raw = $env:PROCESSOR_ARCHITEW6432
    }
    if ([string]::IsNullOrWhiteSpace($raw)) {
        try {
            $raw = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
        } catch {
            $raw = ""
        }
    }
    switch ($raw.Trim().ToLowerInvariant()) {
        "x64"   { return "amd64" }
        "amd64" { return "amd64" }
        "arm64" { return "arm64" }
        default { throw "Unsupported architecture: $raw (supported: amd64, arm64)" }
    }
}

function Install-TokenPulseAgent {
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

    # Ensure TLS 1.2 is enabled on Windows PowerShell 5.1.
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    } catch {
        # Ignore on platforms where ServicePointManager is unsupported.
    }

    $Repo = "TJRedwolf/tokenpulse"
    $BinaryName = "tokenpulse-agent"
    $Arch = Get-TokenPulseArch
    $Archive = "${BinaryName}_windows_${Arch}.zip"
    $HubUrl = $Url.TrimEnd("/")

    if ([string]::IsNullOrWhiteSpace($Name)) {
        $Name = $env:COMPUTERNAME
    }
    if ([string]::IsNullOrWhiteSpace($Name)) {
        $Name = "windows-device"
    }

    if ($Version -eq "latest") {
        $GitHubBaseUrl = "https://github.com/$Repo/releases/latest/download"
    } else {
        if (-not $Version.StartsWith("v")) {
            $Version = "v$Version"
        }
        $GitHubBaseUrl = "https://github.com/$Repo/releases/download/$Version"
    }

    $TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tokenpulse-" + [System.Guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $TempDir -Force | Out-Null

    try {
        $ZipPath = Join-Path $TempDir $Archive
        Write-Host "Downloading $BinaryName (windows/$Arch, version: $Version)..."

        $DownloadBase = $GitHubBaseUrl
        $Downloaded = $false
        if ($Version -eq "latest") {
            try {
                Invoke-WebRequest -Uri "$HubUrl/downloads/$Archive" -OutFile $ZipPath -UseBasicParsing
                $DownloadBase = "$HubUrl/downloads"
                $Downloaded = $true
            } catch {
                $Downloaded = $false
            }
        }
        if (-not $Downloaded) {
            Invoke-WebRequest -Uri "$GitHubBaseUrl/$Archive" -OutFile $ZipPath -UseBasicParsing
            $DownloadBase = $GitHubBaseUrl
        }

        # Verify checksum if checksums.txt is available.
        $ChecksumsPath = Join-Path $TempDir "checksums.txt"
        try {
            Invoke-WebRequest -Uri "$DownloadBase/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing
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

        $TaskName = "TokenPulseAgent"
        try {
            Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        } catch {
            # Ignore if the task does not exist yet.
        }
        Stop-Process -Name $BinaryName -Force -ErrorAction SilentlyContinue
        Start-Sleep -Milliseconds 300

        $TargetExe = Join-Path $InstallDir "${BinaryName}.exe"
        Copy-Item -Path $SourceExe -Destination $TargetExe -Force
        Write-Host "Installed binary to $TargetExe"

        # Write config.yaml (UTF-8 without BOM)
        $ConfigDir = Join-Path $HOME ".config\tokenpulse"
        New-Item -ItemType Directory -Path $ConfigDir -Force | Out-Null
        $ConfigFile = Join-Path $ConfigDir "config.yaml"

        $ConfigContent = @"
url: "$HubUrl"
token: "$Token"
name: "$Name"
"@
        [System.IO.File]::WriteAllText($ConfigFile, $ConfigContent, (New-Object System.Text.UTF8Encoding($false)))
        Write-Host "Wrote configuration to $ConfigFile"

        # Generate a hidden VBScript launcher so the agent runs with zero console window.
        $LauncherVbs = Join-Path $InstallDir "run-hidden.vbs"
        $VbsExe = $TargetExe.Replace('"', '""')
        $VbsCfg = $ConfigFile.Replace('"', '""')
        $VbsContent = @"
Set sh = CreateObject("WScript.Shell")
sh.Run """$VbsExe"" run --config ""$VbsCfg""", 0, True
"@
        Set-Content -Path $LauncherVbs -Value $VbsContent -Encoding Unicode

        # Register Scheduled Task to run silently at logon without a 72h execution limit.
        $WScriptExe = Join-Path $env:SystemRoot "System32\wscript.exe"
        $Action = New-ScheduledTaskAction -Execute $WScriptExe -Argument "//B //Nologo `"$LauncherVbs`""
        $Trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
        $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Days 0) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -Hidden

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
}

if (-not [string]::IsNullOrWhiteSpace($Url) -and -not [string]::IsNullOrWhiteSpace($Token)) {
    Install-TokenPulseAgent -Url $Url -Token $Token -Name $Name -Version $Version
}
