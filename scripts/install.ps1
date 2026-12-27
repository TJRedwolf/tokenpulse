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
    [switch]$SkipChecksum,

    [Parameter(Mandatory = $false)]
    [switch]$Uninstall
)

function Uninstall-TokenPulseAgent {
    [CmdletBinding()]
    param()

    $TaskName = "TokenPulseAgent"
    try {
        Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
    } catch {
        # Ignore if the task does not exist.
    }
    $TargetExe = Join-Path $env:LOCALAPPDATA "Programs\tokenpulse\tokenpulse-agent.exe"
    Get-Process -Name "tokenpulse-agent" -ErrorAction SilentlyContinue | Where-Object {
        $_.Path -eq $TargetExe
    } | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 300
    [Environment]::SetEnvironmentVariable("TOKENPULSE_WINDOWS_TASK_NAME", $null, "User")
    $paths = @(
        (Join-Path $env:LOCALAPPDATA "Programs\tokenpulse"),
        (Join-Path $env:LOCALAPPDATA "tokenpulse"),
        (Join-Path $HOME ".config\tokenpulse"),
        (Join-Path $HOME ".local\state\tokenpulse")
    )
    foreach ($p in $paths) {
        if (Test-Path $p) {
            Remove-Item -Path $p -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
    Write-Host "TokenPulse Agent uninstalled."
}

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
    try {
        $parsedHub = [System.Uri]$HubUrl
        if ($parsedHub.Scheme -eq "http") {
            $hubHost = ($parsedHub.Host -replace '^\[|\]$', '').ToLowerInvariant()
            $hubIsLoopback = $hubHost -eq "localhost" -or $hubHost.EndsWith(".localhost") -or $hubHost -eq "::1"
            if (-not $hubIsLoopback) {
                [System.Net.IPAddress]$parsedHubAddr = $null
                if ([System.Net.IPAddress]::TryParse($hubHost, [ref]$parsedHubAddr) -and [System.Net.IPAddress]::IsLoopback($parsedHubAddr)) {
                    $hubIsLoopback = $true
                }
            }
            if (-not $hubIsLoopback) {
                Write-Warning "Hub URL uses plain HTTP; the device token and usage metadata will be sent unencrypted. Prefer HTTPS or a loopback address."
            }
        }
    } catch {
        # URL validation is handled by the download calls below.
    }

    if ([string]::IsNullOrWhiteSpace($Name)) {
        $Name = $env:COMPUTERNAME
    }
    if ([string]::IsNullOrWhiteSpace($Name)) {
        $Name = "windows-device"
    }

    if ($Version -eq "latest") {
        $GitHubBaseUrl = "https://github.com/$Repo/releases/latest/download"
    } else {
        if ($Version -notmatch '^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$') {
            throw "Invalid -Version '$Version' (expected 'latest' or semver tag like v0.5.2)."
        }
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

        $NoCacheHeaders = @{
            "Cache-Control" = "no-cache"
            "Pragma"        = "no-cache"
        }
        $CacheBust = [System.Guid]::NewGuid().ToString("N")

        $DownloadBase = $GitHubBaseUrl
        $Downloaded = $false
        $FromHub = $false
        if ($Version -eq "latest") {
            $HubDownloadBase = "$HubUrl/downloads"
            try {
                $pubCfg = Invoke-RestMethod -Uri "$HubUrl/api/tokenpulse/public-config?_cb=$CacheBust" -Headers $NoCacheHeaders -UseBasicParsing
                if ($pubCfg -and $pubCfg.versioned_downloads -eq $true -and -not [string]::IsNullOrWhiteSpace($pubCfg.hub_version)) {
                    $rawHubVer = $pubCfg.hub_version.Trim()
                    if ($rawHubVer -match '^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$') {
                        if (-not $rawHubVer.StartsWith("v")) {
                            $rawHubVer = "v$rawHubVer"
                        }
                        $escapedVer = [System.Uri]::EscapeDataString($rawHubVer)
                        $HubDownloadBase = "$HubUrl/downloads/$escapedVer"
                    }
                }
            } catch {
                # Fall back to unversioned /downloads on older Hubs or transient public-config errors.
            }

            try {
                Invoke-WebRequest -Uri "$HubDownloadBase/$Archive`?_cb=$CacheBust" -OutFile $ZipPath -Headers $NoCacheHeaders -UseBasicParsing
                $DownloadBase = $HubDownloadBase
                $Downloaded = $true
                $FromHub = $true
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
            $ArchivePattern = "\s\*?$([regex]::Escape($Archive))\s*$"

            $VerifyAttempt = {
                param([string]$BustToken)
                if ($FromHub) {
                    Invoke-WebRequest -Uri "$DownloadBase/checksums.txt?_cb=$BustToken" -OutFile $ChecksumsPath -Headers $NoCacheHeaders -UseBasicParsing
                } else {
                    Invoke-WebRequest -Uri "$DownloadBase/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing
                }
                $expectedLine = Get-Content $ChecksumsPath | Where-Object { $_ -match $ArchivePattern } | Select-Object -First 1
                if (-not $expectedLine) {
                    throw "Checksum entry for $Archive not found in checksums.txt."
                }
                $expectedHash = ($expectedLine.Trim() -split "\s+")[0].ToLowerInvariant()
                if ($expectedHash -notmatch '^[0-9a-f]{64}$') {
                    throw "Invalid SHA-256 checksum entry for $Archive in checksums.txt."
                }
                $actualHash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
                return @{
                    Expected = $expectedHash
                    Actual   = $actualHash
                    Matched  = ($actualHash -eq $expectedHash)
                }
            }

            $verifyResult = & $VerifyAttempt $CacheBust
            if (-not $verifyResult.Matched -and $FromHub) {
                Write-Warning "Checksum mismatch on first download of $Archive (expected: $($verifyResult.Expected), actual: $($verifyResult.Actual)); retrying with cache bypass..."
                $RetryBust = [System.Guid]::NewGuid().ToString("N")
                Invoke-WebRequest -Uri "$DownloadBase/$Archive`?_cb=$RetryBust" -OutFile $ZipPath -Headers $NoCacheHeaders -UseBasicParsing
                $verifyResult = & $VerifyAttempt $RetryBust
            }
            if (-not $verifyResult.Matched) {
                throw "Checksum mismatch for $Archive (expected: $($verifyResult.Expected), actual: $($verifyResult.Actual))"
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
            foreach ($existingRule in @($dirAcl.Access)) {
                [void]$dirAcl.RemoveAccessRuleSpecific($existingRule)
            }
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
        if (Test-Path $ConfigFile) {
            $BackupFile = "$ConfigFile.bak"
            Copy-Item -Path $ConfigFile -Destination $BackupFile -Force
            try {
                $bakAcl = Get-Acl -Path $BackupFile
                $bakAcl.SetAccessRuleProtection($true, $false)
                foreach ($existingRule in @($bakAcl.Access)) {
                    [void]$bakAcl.RemoveAccessRuleSpecific($existingRule)
                }
                $bakRule = New-Object System.Security.AccessControl.FileSystemAccessRule($currentUser, "FullControl", "Allow")
                $bakAcl.SetAccessRule($bakRule)
                Set-Acl -Path $BackupFile -AclObject $bakAcl
            } catch {
                # Non-fatal if backup ACL adjustment fails; primary config ACL is strictly enforced below.
            }
            Write-Host "Backed up existing configuration to $BackupFile"
        }

        $ConfigContent = @"
url: "$YamlUrl"
token: "$YamlToken"
name: "$YamlName"
"@
        $ConfigTmp = Join-Path $ConfigDir (".config.yaml.tmp." + [System.Guid]::NewGuid().ToString("N"))
        try {
            New-Item -ItemType File -Path $ConfigTmp -Force | Out-Null
            $acl = Get-Acl -Path $ConfigTmp
            $acl.SetAccessRuleProtection($true, $false)
            foreach ($existingRule in @($acl.Access)) {
                [void]$acl.RemoveAccessRuleSpecific($existingRule)
            }
            $rule = New-Object System.Security.AccessControl.FileSystemAccessRule($currentUser, "FullControl", "Allow")
            $acl.SetAccessRule($rule)
            Set-Acl -Path $ConfigTmp -AclObject $acl
            [System.IO.File]::WriteAllText($ConfigTmp, $ConfigContent, (New-Object System.Text.UTF8Encoding($false)))
            Move-Item -Path $ConfigTmp -Destination $ConfigFile -Force
        } catch {
            if (Test-Path $ConfigTmp) {
                Remove-Item -Path $ConfigTmp -Force -ErrorAction SilentlyContinue
            }
            throw "Failed to write restricted configuration to ${ConfigFile}: $_"
        }
        Write-Host "Wrote configuration to $ConfigFile (owner-only ACL)"

        # Register Scheduled Task via conhost.exe --headless (bypasses Windows Terminal popup and avoids VBScript)
        # with both logon and 5-minute keep-alive triggers.
        [Environment]::SetEnvironmentVariable("TOKENPULSE_WINDOWS_TASK_NAME", $TaskName, "User")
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

if ($Uninstall) {
    Uninstall-TokenPulseAgent
} elseif (-not [string]::IsNullOrWhiteSpace($Url) -and -not [string]::IsNullOrWhiteSpace($Token)) {
    Install-TokenPulseAgent -Url $Url -Token $Token -Name $Name -Version $Version -SkipChecksum:$SkipChecksum
} elseif (-not [string]::IsNullOrWhiteSpace($Url) -or -not [string]::IsNullOrWhiteSpace($Token)) {
    throw "Both -Url and -Token are required when running install.ps1 directly."
}
