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
Copy-Item -LiteralPath (Join-Path $project 'LICENSE'), (Join-Path $project 'THIRD_PARTY_NOTICES.md') -Destination $targetDir
Push-Location -LiteralPath $project
try {
    $modules = go list -tags=nomsgpack -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/aivemem |
        Where-Object { $_ } | Sort-Object -Unique
    if ($LASTEXITCODE -ne 0) { throw 'Could not locate dependency licenses' }
    foreach ($module in $modules) {
        $name, $version, $directory = $module -split '\|', 3
        $licenseDir = Join-Path $targetDir ("licenses/" + $name + '@' + $version)
        $licenses = Get-ChildItem -LiteralPath $directory -File | Where-Object {
            $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE)(\.|-|$)'
        }
        if ($licenses) {
            New-Item -ItemType Directory -Path $licenseDir -Force | Out-Null
            $licenses | Copy-Item -Destination $licenseDir -Force
        }
    }
} finally {
    Pop-Location
}
