$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2

# The release workflow fills these in for published installers.
$defaultTag = ''
$defaultVersion = ''

function Get-NativeArchitecture {
    $processor = Get-CimInstance -ClassName Win32_Processor -Property Architecture -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($processor) {
        switch ($processor.Architecture) {
            9 { return 'amd64' }
            12 { return 'arm64' }
            default { throw 'AiveMemory supports Windows AMD64 and ARM64.' }
        }
    }
    $architecture = $env:PROCESSOR_ARCHITEW6432
    if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITECTURE }
    switch ($architecture) {
        'AMD64' { return 'amd64' }
        'ARM64' { return 'arm64' }
        default { throw 'Unable to identify a supported Windows architecture.' }
    }
}

function Get-ReleaseInfo([uri] $Repository, [string] $DefaultTag, [string] $DefaultVersion) {
    $explicit = $env:AIVEMEM_VERSION
    if ($explicit) {
        if ($explicit -cnotmatch '^v?([0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?)$') {
            throw 'Expected an AiveMemory version such as v1.4.0.'
        }
        $version = $Matches[1]
        return [pscustomobject]@{ Version = $version; Tag = "v$version" }
    }
    $tag = $DefaultTag
    $version = $DefaultVersion
    if (-not $tag) {
        $latestUrl = $Repository.AbsoluteUri.TrimEnd('/') + '/releases/latest'
        $response = Invoke-WebRequest -Uri $latestUrl -UseBasicParsing -UserAgent 'AiveMemory-Installer' -TimeoutSec 60
        $resolvedUrl = if ($PSVersionTable.PSEdition -eq 'Desktop') {
            $response.BaseResponse.ResponseUri
        } else {
            $response.BaseResponse.RequestMessage.RequestUri
        }
        $tagPrefix = $Repository.AbsolutePath.TrimEnd('/') + '/releases/tag/'
        if ($resolvedUrl.Authority -ne $Repository.Authority -or $resolvedUrl.Scheme -ne $Repository.Scheme -or
            -not $resolvedUrl.AbsolutePath.StartsWith($tagPrefix, [StringComparison]::Ordinal)) {
            throw 'Could not resolve the latest AiveMemory release.'
        }
        $tag = $resolvedUrl.AbsolutePath.Substring($tagPrefix.Length)
    }
    if (-not $version) {
        if ($tag -cnotmatch '^v(.+)$') { throw 'Could not determine the AiveMemory version.' }
        $version = $Matches[1]
    }
    if ($version -cnotmatch '^([0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?)$') {
        throw 'Expected an AiveMemory version such as v1.4.0.'
    }
    $version = $Matches[1]
    return [pscustomobject]@{ Version = $version; Tag = $tag }
}

function Save-ReleaseFile([string] $Url, [string] $Path) {
    Invoke-WebRequest -Uri $Url -UseBasicParsing -UserAgent 'AiveMemory-Installer' -TimeoutSec 120 -OutFile $Path
}

function Expand-VerifiedExecutable([string] $Archive, [string] $EntryName, [string] $Destination) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead($Archive)
    try {
        $entries = @($zip.Entries | Where-Object { $_.FullName.Replace('\', '/') -ceq $EntryName })
        if ($entries.Count -ne 1) { throw 'The release archive did not contain one AiveMemory executable.' }
        $source = $entries[0].Open()
        try {
            $target = [IO.File]::Open($Destination, [IO.FileMode]::CreateNew)
            try { $source.CopyTo($target) } finally { $target.Dispose() }
        } finally {
            $source.Dispose()
        }
    } finally {
        $zip.Dispose()
    }
}

function Read-BinaryVersion([string] $Executable) {
    $versionOutput = @(& $Executable version)
    if ($LASTEXITCODE -ne 0 -or $versionOutput.Count -ne 1 -or $versionOutput[0] -cnotmatch '^aivemem ([0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?)$') {
        throw "Could not read the AiveMemory version from $Executable."
    }
    return $Matches[1]
}

function Add-PathEntry([string] $Path, [string] $Directory) {
    if (-not $Path) { return $Directory }
    foreach ($entry in ($Path -split ';')) {
        $expanded = [Environment]::ExpandEnvironmentVariables($entry.Trim().Trim('"')).Replace('/', '\').TrimEnd('\')
        if ($expanded -eq $Directory.TrimEnd('\')) { return $Path }
    }
    return "$Directory;$Path"
}

function Add-AiveMemoryPath([string] $Directory) {
    $environment = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
    try {
        # Preserve expandable entries like %USERPROFILE% and their registry type.
        $userPath = $environment.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $updatedPath = Add-PathEntry $userPath $Directory
        if ($updatedPath -cne $userPath) {
            $kind = if ($environment.GetValueNames() -contains 'Path') { $environment.GetValueKind('Path') } else {
                [Microsoft.Win32.RegistryValueKind]::String
            }
            $environment.SetValue('Path', $updatedPath, $kind)
        }
    } finally {
        $environment.Dispose()
    }
    $env:Path = Add-PathEntry $env:Path $Directory
    if ($updatedPath -cne $userPath) {
        if (-not ('AiveMemoryInstaller.EnvironmentNotice' -as [type])) {
            Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

namespace AiveMemoryInstaller {
    public static class EnvironmentNotice {
        [DllImport("user32.dll", CharSet = CharSet.Unicode)]
        private static extern IntPtr SendMessageTimeout(IntPtr window, uint message, UIntPtr wParam,
            string lParam, uint flags, uint timeout, out UIntPtr result);

        public static void Notify() {
            UIntPtr result;
            SendMessageTimeout(new IntPtr(0xffff), 0x001a, UIntPtr.Zero, "Environment", 2, 1000, out result);
        }
    }
}
'@
        }
        [AiveMemoryInstaller.EnvironmentNotice]::Notify()
    }
}

function Register-AiveMemoryStartupTask([string] $Name, [string] $UserSid, [string] $Executable,
                                       [string] $WorkingDirectory, [string[]] $Arguments) {
    # Quote each argument using Windows command-line escaping for quotes and trailing backslashes.
    $commandLine = ($Arguments | ForEach-Object {
        '"' + ($_ -replace '(\\*)"', '$1$1\"' -replace '(\\+)$', '$1$1') + '"'
    }) -join ' '
    $action = New-ScheduledTaskAction -Execute $Executable -Argument $commandLine -WorkingDirectory $WorkingDirectory
    $trigger = New-ScheduledTaskTrigger -AtStartup
    $principal = New-ScheduledTaskPrincipal -UserId $UserSid -LogonType S4U -RunLevel Limited
    $settings = @{
        ExecutionTimeLimit = [TimeSpan]::Zero
        StartWhenAvailable = $true
        AllowStartIfOnBatteries = $true
        DontStopIfGoingOnBatteries = $true
        MultipleInstances = 'IgnoreNew'
        RestartCount = 3
        RestartInterval = [TimeSpan]::FromMinutes(1)
    }
    $settings = New-ScheduledTaskSettingsSet @settings
    Register-ScheduledTask -TaskName $Name -TaskPath '\' -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force |
        Out-Null
}

if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
    throw 'Run this installer on Windows. Linux and macOS use aivemem-install.sh.'
}
$taskName = $null
$configArguments = @()
if ($env:AIVEMEM_NO_AUTOSTART -ne '1') {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    try {
        if (-not ([Security.Principal.WindowsPrincipal] $identity).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
            throw 'Run PowerShell as administrator using the intended AiveMemory account to enable boot startup. Set AIVEMEM_NO_AUTOSTART=1 for a manual installation.'
        }
        $taskUserSid = $identity.User.Value
    } finally {
        $identity.Dispose()
    }
    $taskName = "AiveMemory-$taskUserSid"
    $workingDirectory = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath('.')
    $configPath = if ($env:AIVEMEM_CONFIG) {
        $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($env:AIVEMEM_CONFIG)
    } else {
        Join-Path $env:APPDATA 'aivemem\config.toml'
    }
    $configArguments = @('--config', $configPath)
    $serveArguments = @('serve') + $configArguments
    if ($env:AIVEMEM_DATA_DIR) { $serveArguments += @('--data-dir', $env:AIVEMEM_DATA_DIR) }
    if ($env:AIVEMEM_LISTEN) { $serveArguments += @('--listen', $env:AIVEMEM_LISTEN) }
}
$repo = if ($env:AIVEMEM_RELEASE_BASE) {
    [uri] $env:AIVEMEM_RELEASE_BASE
} else {
    [uri] 'https://github.com/aidreamwin/AiveMemory'
}
if (-not $repo.IsAbsoluteUri -or ($repo.Scheme -ne 'https' -and -not ($repo.Scheme -eq 'http' -and $repo.IsLoopback)) -or
    $repo.UserInfo -or $repo.Query -or $repo.Fragment) {
    throw 'AIVEMEM_RELEASE_BASE must be an HTTPS repository URL or a loopback HTTP URL without credentials, a query, or a fragment.'
}
$installDirectory = if ($env:AIVEMEM_INSTALL_DIR) {
    $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($env:AIVEMEM_INSTALL_DIR)
} else {
    Join-Path $env:LOCALAPPDATA 'AiveMemory\bin'
}
$installDirectory = [IO.Directory]::CreateDirectory($installDirectory).FullName
$destination = Join-Path $installDirectory 'aivemem.exe'
try {
    $installLock = [IO.File]::Open((Join-Path $installDirectory '.aivemem-install.lock'), [IO.FileMode]::OpenOrCreate,
        [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
} catch [IO.IOException] {
    throw "Could not lock $installDirectory for installation. Close any other AiveMemory installer and try again."
}

$originalProtocol = [Net.ServicePointManager]::SecurityProtocol
$stage = $null
$resumeTask = $false
try {
    if ($PSVersionTable.PSEdition -eq 'Desktop') {
        [Net.ServicePointManager]::SecurityProtocol = $originalProtocol -bor [Net.SecurityProtocolType]::Tls12
    }
    $release = Get-ReleaseInfo $repo $defaultTag $defaultVersion
    $version = $release.Version
    $downloadTag = $release.Tag
    $installedVersion = if (Test-Path -LiteralPath $destination -PathType Leaf) { Read-BinaryVersion $destination }
    $sourceBinary = $destination

    if ($installedVersion -cne $version) {
        $architecture = Get-NativeArchitecture
        $assetName = "aivemem-$version-windows-$architecture"
        $filename = "$assetName.zip"
        $downloadBase = $repo.AbsoluteUri.TrimEnd('/') + "/releases/download/$downloadTag"
        $stage = [IO.Directory]::CreateDirectory((Join-Path $installDirectory ('stage-' + [guid]::NewGuid().ToString('N'))))
        $zipPath = Join-Path $stage.FullName $filename
        $checksumPath = Join-Path $stage.FullName "$filename.sha256"
        Write-Host "Downloading AiveMemory $version for Windows $architecture..."
        Save-ReleaseFile "$downloadBase/$filename" $zipPath
        Save-ReleaseFile "$downloadBase/$filename.sha256" $checksumPath
        $checksum = [IO.File]::ReadAllText($checksumPath).Trim()
        $checksumPattern = '^([0-9a-fA-F]{64})[ \t]+\*?' + [regex]::Escape($filename) + '$'
        if ($checksum -cnotmatch $checksumPattern) { throw 'The release checksum file is invalid.' }
        if ((Get-FileHash -LiteralPath $zipPath -Algorithm SHA256).Hash -ne $Matches[1]) {
            throw 'The AiveMemory download failed its SHA-256 check.'
        }
        $sourceBinary = Join-Path $stage.FullName 'aivemem.exe'
        Expand-VerifiedExecutable $zipPath "$assetName/aivemem.exe" $sourceBinary
        if ((Read-BinaryVersion $sourceBinary) -cne $version) {
            throw 'The downloaded AiveMemory executable does not match the requested version.'
        }
    }

    & $sourceBinary init @configArguments --if-needed | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'AiveMemory configuration initialization failed.' }

    if ($installedVersion -and $installedVersion -cne $version) {
        $backups = [IO.Directory]::CreateDirectory((Join-Path $installDirectory 'backups')).FullName
        $snapshotName = [DateTime]::UtcNow.ToString('yyyyMMdd-HHmmss-fff') + '-' + [guid]::NewGuid().ToString('N') + '.db'
        $snapshot = Join-Path $backups $snapshotName
        & $sourceBinary backup @configArguments --if-exists --output $snapshot --yes | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'AiveMemory database backup failed. The installed version is still available.' }
        if (Test-Path -LiteralPath $snapshot -PathType Leaf) { Write-Host "Database backup saved to $snapshot" }
    }

    if ($taskName) {
        $task = Get-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction SilentlyContinue
        if ($task -and $task.State -in @('Running', 'Queued')) {
            Stop-ScheduledTask -InputObject $task
            $resumeTask = $true
            $deadline = [DateTime]::UtcNow.AddSeconds(15)
            while ((Get-ScheduledTask -TaskName $taskName -TaskPath '\').State -in @('Running', 'Queued')) {
                if ([DateTime]::UtcNow -ge $deadline) { throw "Timed out stopping scheduled task $taskName." }
                Start-Sleep -Milliseconds 200
            }
        }
    }

    if ($installedVersion -and $installedVersion -cne $version) {
        $previous = Join-Path $installDirectory ('.previous-' + [guid]::NewGuid().ToString('N') + '.exe')
        try {
            [IO.File]::Replace($sourceBinary, $destination, $previous)
        } catch {
            if ([IO.File]::Exists($previous) -and -not [IO.File]::Exists($destination)) {
                [IO.File]::Move($previous, $destination)
            }
            throw
        }
        try { [IO.File]::Delete($previous) } catch [IO.IOException] {
            Write-Verbose "The running instance still holds $previous."
        } catch [UnauthorizedAccessException] {
            Write-Verbose "The running instance still holds $previous."
        }
    } elseif (-not $installedVersion) {
        [IO.File]::Move($sourceBinary, $destination)
    }

    if ($env:AIVEMEM_NO_PATH -ne '1') { Add-AiveMemoryPath $installDirectory }
    Write-Host "AiveMemory $version is ready at $destination."
    if ($taskName) {
        Register-AiveMemoryStartupTask $taskName $taskUserSid $destination $workingDirectory $serveArguments
        Start-ScheduledTask -TaskName $taskName -TaskPath '\'
        $resumeTask = $false
        Write-Host "Boot startup enabled for scheduled task $taskName."
    } elseif ($installedVersion -and $installedVersion -cne $version) {
        Write-Host 'Restart any running AiveMemory service to load the new version.'
    } elseif (-not $installedVersion) {
        Write-Host 'Run aivemem serve to start AiveMemory.'
    }
} finally {
    if ($resumeTask) {
        Start-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction Continue
    }
    [Net.ServicePointManager]::SecurityProtocol = $originalProtocol
    $installLock.Dispose()
    if ($stage) {
        $resolvedStage = (Resolve-Path -LiteralPath $stage.FullName).ProviderPath
        if ((Split-Path -Parent $resolvedStage) -ne $installDirectory -or (Split-Path -Leaf $resolvedStage) -notmatch '^stage-[a-f0-9]{32}$') {
            throw 'Unexpected installer staging directory.'
        }
        Remove-Item -LiteralPath $resolvedStage -Recurse -Force
    }
}
