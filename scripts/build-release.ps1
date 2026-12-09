param([string] $Output = 'dist')
$ErrorActionPreference = 'Stop'
$project = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
if (-not [IO.Path]::IsPathRooted($Output)) {
    $Output = Join-Path $project $Output
}
$targetDir = (New-Item -ItemType Directory -Path $Output -Force).FullName
$targets = @(
    @('windows', 'amd64'), @('windows', 'arm64'),
    @('linux', 'amd64'), @('linux', 'arm64'),
    @('darwin', 'amd64'), @('darwin', 'arm64')
)
$jobs = foreach ($target in $targets) {
    Start-Job -ArgumentList $project, $targetDir, $target[0], $target[1] -ScriptBlock {
        param($repo, $outputDir, $platform, $arch)
        $ErrorActionPreference = 'Stop'
        Set-Location -LiteralPath $repo
        $env:GOOS = $platform
        $env:GOARCH = $arch
        $env:CGO_ENABLED = '0'
        $suffix = if ($platform -eq 'windows') { '.exe' } else { '' }
        $name = "aivemem-$platform-$arch$suffix"
        $binary = Join-Path $outputDir $name
        go build -p 4 -trimpath -buildvcs=false -mod=readonly -tags=nomsgpack '-ldflags=-s -w' -o $binary ./cmd/aivemem
        if ($LASTEXITCODE -ne 0) { throw "go build failed for $platform/$arch" }
        $hash = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash.ToLowerInvariant()
        "$hash  $name" | Set-Content -LiteralPath "$binary.sha256" -Encoding ascii
        "$name $((Get-Item -LiteralPath $binary).Length) bytes"
    }
}
try {
    $jobs | Receive-Job -Wait
    if ($jobs.Where({$_.State -ne 'Completed'}).Count -ne 0) { throw 'Release build failed' }
} finally {
    $jobs | Remove-Job -Force
}
& (Join-Path $PSScriptRoot 'copy-licenses.ps1') -Output $targetDir
