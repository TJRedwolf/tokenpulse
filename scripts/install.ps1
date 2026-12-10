[CmdletBinding()]
param(
    [Parameter(Mandatory = $false)]
    [string]$Url = "",

    [Parameter(Mandatory = $false)]
    [string]$Token = "",

    [Parameter(Mandatory = $false)]
    [string]$Name = $env:COMPUTERNAME,

    [Parameter(Mandatory = $false)]
    [string]$Version = "latest",

    [Parameter(Mandatory = $false)]
    [switch]$SkipChecksum
)

function Get-TokenPulseArch {
    $raw = $env:PROCESSOR_ARCHITEW6432
    if ([string]::IsNullOrWhiteSpace($raw)) {
        $raw = $env:PROCESSOR_ARCHITECTURE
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
        [string]$Version = "latest",

        [Parameter(Mandatory = $false)]
        [switch]$SkipChecksum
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

        # Verify checksum (fail-closed unless -SkipChecksum is passed).
        if ($SkipChecksum) {
            Write-Warning "Skipping SHA-256 checksum verification (-SkipChecksum)."
        } else {
            $ChecksumsPath = Join-Path $TempDir "checksums.txt"
            Invoke-WebRequest -Uri "$DownloadBase/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing
            $ExpectedLine = Get-Content $ChecksumsPath | Where-Object { $_ -match "\s$([regex]::Escape($Archive))$" } | Select-Object -First 1
            if (-not $ExpectedLine) {
                throw "Checksum entry for $Archive not found in checksums.txt."
            }
            $ExpectedHash = ($ExpectedLine -split "\s+")[0].ToLowerInvariant()
            $ActualHash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($ActualHash -ne $ExpectedHash) {
                throw "Checksum mismatch for $Archive (expected: $ExpectedHash, actual: $ActualHash)"
            }
            Write-Host "Checksum verified."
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
        $TargetExe = Join-Path $InstallDir "${BinaryName}.exe"
        Get-Process -Name $BinaryName -ErrorAction SilentlyContinue | Where-Object {
            $_.Path -eq $TargetExe
        } | Stop-Process -Force -ErrorAction SilentlyContinue
        Start-Sleep -Milliseconds 300

        Copy-Item -Path $SourceExe -Destination $TargetExe -Force
        Write-Host "Installed binary to $TargetExe"

        # Validate & escape YAML double-quoted values, and restrict ACLs to current user.
        foreach ($val in @($HubUrl, $Token, $Name)) {
            if ($val -match "[\r\n\x00-\x1F]") {
                throw "Configuration value contains invalid control characters or newlines."
            }
        }
        $YamlUrl = $HubUrl.Replace('\', '\\').Replace('"', '\"')
        $YamlToken = $Token.Replace('\', '\\').Replace('"', '\"')
        $YamlName = $Name.Replace('\', '\\').Replace('"', '\"')

        $ConfigDir = Join-Path $HOME ".config\tokenpulse"
        New-Item -ItemType Directory -Path $ConfigDir -Force | Out-Null
        $currentUser = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name

        try {
            $dirAcl = Get-Acl -Path $ConfigDir
            $dirAcl.SetAccessRuleProtection($true, $false)
            $dirRule = New-Object System.Security.AccessControl.FileSystemAccessRule(
                $currentUser,
                "FullControl",
                "ContainerInherit,ObjectInherit",
                "None",
                "Allow"
            )
            $dirAcl.SetAccessRule($dirRule)
            Set-Acl -Path $ConfigDir -AclObject $dirAcl
        } catch {
            throw "Failed to restrict ACLs on ${ConfigDir}: $_"
        }

        $ConfigFile = Join-Path $ConfigDir "config.yaml"
        if (-not (Test-Path $ConfigFile)) {
            New-Item -ItemType File -Path $ConfigFile -Force | Out-Null
        }
        try {
            $acl = Get-Acl -Path $ConfigFile
            $acl.SetAccessRuleProtection($true, $false)
            $rule = New-Object System.Security.AccessControl.FileSystemAccessRule($currentUser, "FullControl", "Allow")
            $acl.SetAccessRule($rule)
            Set-Acl -Path $ConfigFile -AclObject $acl
        } catch {
            throw "Failed to restrict ACLs on ${ConfigFile}: $_"
        }

        $ConfigContent = @"
url: "$YamlUrl"
token: "$YamlToken"
name: "$YamlName"
"@
        [System.IO.File]::WriteAllText($ConfigFile, $ConfigContent, (New-Object System.Text.UTF8Encoding($false)))
        Write-Host "Wrote configuration to $ConfigFile (owner-only ACL)"

        # Register Scheduled Task via conhost.exe --headless (bypasses Windows Terminal popup and avoids VBScript)
        # with both logon and 5-minute keep-alive triggers.
        $ConhostExe = Join-Path $env:SystemRoot "System32\conhost.exe"
        $Action = New-ScheduledTaskAction -Execute $ConhostExe -Argument "--headless `"$TargetExe`" run --config `"$ConfigFile`""
        $LogonTrigger = New-ScheduledTaskTrigger -AtLogOn -User $currentUser
        $KeepAliveTrigger = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) -RepetitionInterval (New-TimeSpan -Minutes 5)
        $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Days 0) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew -Hidden

        Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger @($LogonTrigger, $KeepAliveTrigger) -Settings $Settings -Force | Out-Null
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
    Install-TokenPulseAgent -Url $Url -Token $Token -Name $Name -Version $Version -SkipChecksum:$SkipChecksum
}
