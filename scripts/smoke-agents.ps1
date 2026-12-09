param(
    [Parameter(Mandatory = $true)] [string] $Binary,
    [int] $Port = 0
)
$ErrorActionPreference = 'Stop'
$listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, $Port)
$listener.Start()
$Port = $listener.LocalEndpoint.Port
$listener.Stop()
$binaryPath = (Resolve-Path -LiteralPath $Binary).Path
$sandbox = New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ("aivememory-agent-test-" + [guid]::NewGuid().ToString('N')))
$url = "http://127.0.0.1:$Port"
$originalEnvironment = @{}
$testEnvironment = @{
    AIVEMEM_ADMIN_TOKEN = [guid]::NewGuid().ToString('N')
    AIVEMEM_TOKEN = [guid]::NewGuid().ToString('N')
    AIVEMEM_LISTEN = "127.0.0.1:$Port"
    AIVEMEM_URL = $url
    AIVEMEM_DATA_DIR = (Join-Path $sandbox.FullName 'data')
    CLAUDE_CONFIG_DIR = (Join-Path $sandbox.FullName 'claude')
    OPENCODE_DISABLE_AUTOUPDATE = 'true'
    OPENCODE_DISABLE_MODELS_FETCH = 'true'
    OPENCODE_CONFIG = $null
    OPENCODE_CONFIG_DIR = $null
    OPENCODE_CONFIG_CONTENT = $null
    OPENCODE_PORT = $null
    OPENCODE_SERVER_USERNAME = 'opencode'
    OPENCODE_SERVER_PASSWORD = [guid]::NewGuid().ToString('N')
    XDG_CONFIG_HOME = (Join-Path $sandbox.FullName 'opencode-config')
    XDG_DATA_HOME = (Join-Path $sandbox.FullName 'opencode-data')
    XDG_CACHE_HOME = (Join-Path $sandbox.FullName 'opencode-cache')
    XDG_STATE_HOME = (Join-Path $sandbox.FullName 'opencode-state')
}
$process = $null
$openCodeProcess = $null
$locationPushed = $false
try {
    foreach ($entry in $testEnvironment.GetEnumerator()) {
        $originalEnvironment[$entry.Key] = [Environment]::GetEnvironmentVariable($entry.Key, 'Process')
        [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value, 'Process')
    }
    Push-Location -LiteralPath $sandbox.FullName
    $locationPushed = $true
    @"
[server]
listen = "127.0.0.1:$Port"
data_dir = "./data"

[[auth.profiles]]
id = "synthetic-smoke-agent"
token_env = "AIVEMEM_TOKEN"
capabilities = ["memory:read"]
"@ | Set-Content -LiteralPath 'smoke.toml' -Encoding ascii
    $log = Join-Path $sandbox.FullName 'runtime.log'
    $process = Start-Process -FilePath $binaryPath -ArgumentList @('serve', '--config', 'smoke.toml') -WorkingDirectory $sandbox.FullName -WindowStyle Hidden -RedirectStandardError $log -PassThru
    $ready = $false
    for ($i = 0; $i -lt 40; $i++) {
        if ($process.HasExited) { throw "AiveMemory exited with $($process.ExitCode): $(Get-Content -LiteralPath $log -Raw)" }
        try {
            $health = Invoke-RestMethod -Uri "$url/healthz" -TimeoutSec 1
            if ($health.status -eq 'ok') { $ready = $true; break }
        } catch {
            Start-Sleep -Milliseconds 150
        }
    }
    if (-not $ready) { throw "AiveMemory did not become ready: $(Get-Content -LiteralPath $log -Raw)" }
    "Process working set: $([math]::Round($process.WorkingSet64 / 1MB, 1)) MiB"
    [Environment]::SetEnvironmentVariable('AIVEMEM_TOKEN', $testEnvironment.AIVEMEM_ADMIN_TOKEN, 'Process')
    @{
        scope = @{ kind = 'user' }
        type = 'lesson'
        title = 'Verify dependency lock'
        content = 'Use the existing lock file to reproduce dependency installation.'
        evidence = @(@{ kind = 'observation'; reference = 'smoke:checked-lockfile' })
    } | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath 'draft.json' -Encoding ascii
    $draft = & $binaryPath remember --file draft.json | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $draft.status -ne 'candidate') { throw 'CLI candidate creation failed' }
    $approved = & $binaryPath review $draft.id --revision $draft.version --reason 'Smoke verification' --yes | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $approved.status -ne 'active') { throw 'CLI approval failed' }
    $search = & $binaryPath search --query 'dependency lock' | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or @($search.hits).Count -ne 1 -or $search.hits[0].id -ne $draft.id) { throw 'CLI search failed' }
    & $binaryPath backup --output snapshot.db --yes | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'CLI backup failed' }
    & $binaryPath restore --input snapshot.db --data-dir restored --yes
    if ($LASTEXITCODE -ne 0) { throw 'CLI restore failed' }
    & $binaryPath doctor --data-dir restored | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'CLI database check failed' }
    'CLI candidate, approval, recall, backup, restore and integrity check passed'
    [Environment]::SetEnvironmentVariable('AIVEMEM_TOKEN', $testEnvironment.AIVEMEM_TOKEN, 'Process')
    if (Get-Command claude -ErrorAction SilentlyContinue) {
        & claude --version
        @{
            type = 'stdio'
            command = $binaryPath
            args = @('mcp', '--config', (Join-Path $sandbox.FullName 'smoke.toml'))
        } | ConvertTo-Json -Compress | & claude mcp add-json --scope user memory-stdio -
        if ($LASTEXITCODE -ne 0) { throw 'Claude Code MCP configuration failed' }
        $output = & claude mcp list | Out-String
        $output
        if ($LASTEXITCODE -ne 0 -or $output -notmatch '(?i)memory-stdio[^\r\n]*connected') { throw 'Claude Code stdio connection failed' }
    }
    $openCode = Get-Command opencode -ErrorAction SilentlyContinue
    if ($openCode) {
        & opencode --version
        & git init --quiet
        if ($LASTEXITCODE -ne 0) { throw 'OpenCode test workspace initialization failed' }
        & opencode mcp add memory-http --url "$url/mcp" --header 'Authorization=Bearer {env:AIVEMEM_TOKEN}'
        if ($LASTEXITCODE -ne 0) { throw 'OpenCode MCP configuration failed' }
        $openCodeConfigPath = Join-Path $sandbox.FullName 'opencode.json'
        $openCodeConfig = Get-Content -LiteralPath $openCodeConfigPath -Raw | ConvertFrom-Json
        $remote = $openCodeConfig.mcp.servers.'memory-http'
        $remote | Add-Member -NotePropertyName protocol -NotePropertyValue legacy -Force
        $remote | Add-Member -NotePropertyName oauth -NotePropertyValue $false -Force
        $openCodeConfig | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath $openCodeConfigPath -Encoding ascii
        $openCodeExe = $openCode.Source
        if ([IO.Path]::GetExtension($openCodeExe) -ne '.exe') {
            $openCodeExe = Join-Path (Split-Path -Parent $openCodeExe) 'node_modules/@opencode/cli/bin/opencode.exe'
        }
        if (-not (Test-Path -LiteralPath $openCodeExe -PathType Leaf)) { throw 'OpenCode v2 native executable was not found' }
        $openCodeOut = Join-Path $sandbox.FullName 'opencode.out'
        $openCodeErr = Join-Path $sandbox.FullName 'opencode.err'
        $openCodeProcess = Start-Process -FilePath $openCodeExe -ArgumentList @('serve', '--hostname', '127.0.0.1', '--port', '0') -WorkingDirectory $sandbox.FullName -WindowStyle Hidden -RedirectStandardOutput $openCodeOut -RedirectStandardError $openCodeErr -PassThru
        $openCodeURL = $null
        for ($i = 0; $i -lt 40; $i++) {
            if ($openCodeProcess.HasExited) { throw "Private OpenCode server exited with $($openCodeProcess.ExitCode)" }
            if ((Get-Content -LiteralPath $openCodeOut -Raw) -match 'server listening on (http://127\.0\.0\.1:\d+)') {
                $openCodeURL = $Matches[1]
                break
            }
            Start-Sleep -Milliseconds 150
        }
        if (-not $openCodeURL) { throw 'Private OpenCode server did not become ready' }
        # The server initializes remote MCP after the first directory request.
        # Poll its status on one server so list calls do not restart initialization.
        $connected = $false
        for ($i = 0; $i -lt 30; $i++) {
            $output = & opencode mcp list --server $openCodeURL | Out-String
            if ($LASTEXITCODE -eq 0 -and $output -match '(?i)memory-http[^\r\n]*\bconnected\b') {
                $connected = $true
                break
            }
            Start-Sleep -Milliseconds 200
        }
        $output
        if (-not $connected) { throw 'OpenCode Streamable HTTP connection failed' }
    }
} finally {
    if ($null -ne $openCodeProcess -and -not $openCodeProcess.HasExited) {
        Stop-Process -Id $openCodeProcess.Id
        $openCodeProcess.WaitForExit()
    }
    if ($null -ne $process -and -not $process.HasExited) {
        Stop-Process -Id $process.Id
        $process.WaitForExit()
    }
    if ($locationPushed) { Pop-Location }
    foreach ($entry in $originalEnvironment.GetEnumerator()) {
        [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value, 'Process')
    }
    $tempPath = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\', '/') + [IO.Path]::DirectorySeparatorChar
    $sandboxPath = (Resolve-Path -LiteralPath $sandbox.FullName).Path
    if ($sandboxPath.StartsWith($tempPath, [StringComparison]::OrdinalIgnoreCase) -and $sandbox.Name.StartsWith('aivememory-agent-test-')) {
        Remove-Item -LiteralPath $sandboxPath -Recurse -Force
    }
}
