param([Parameter(Mandatory)] [string] $Output)
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$target = (New-Item -ItemType Directory -Path $Output -Force).FullName
Copy-Item -LiteralPath (Join-Path $repo 'LICENSE'), (Join-Path $repo 'THIRD_PARTY_NOTICES.md'), (Join-Path $repo 'THIRD_PARTY_NOTICES.zh-CN.md') -Destination $target
Push-Location -LiteralPath $repo
try {
    $modules = go list -tags=nomsgpack -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/aivemem |
        Where-Object { $_ } | Sort-Object -Unique
    if ($LASTEXITCODE -ne 0) { throw 'Could not locate dependency licenses' }
    foreach ($module in $modules) {
        $name, $version, $directory = $module -split '\|', 3
        $notices = Get-ChildItem -LiteralPath $directory -File | Where-Object {
            $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE)(\.|-|$)'
        }
        if ($notices) {
            $licenseDir = Join-Path $target ("licenses/" + $name + '@' + $version)
            New-Item -ItemType Directory -Path $licenseDir -Force | Out-Null
            $notices | Copy-Item -Destination $licenseDir -Force
        }
    }
} finally {
    Pop-Location
}
