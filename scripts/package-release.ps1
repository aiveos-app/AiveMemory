param(
    [Parameter(Mandatory)] [string] $Binary,
    [Parameter(Mandatory)] [string] $Version,
    [string] $Output = 'release'
)
$ErrorActionPreference = 'Stop'
$binaryFile = Get-Item -LiteralPath $Binary
if ($binaryFile.Name -notmatch '^aivemem-(windows|linux|darwin)-(amd64|arm64)(?:\.exe)?$') {
    throw 'Expected a platform-specific AiveMemory binary'
}
$platform, $architecture = $Matches[1], $Matches[2]
$actualVersion = & $binaryFile.FullName version
if ($LASTEXITCODE -ne 0 -or $actualVersion -ne "aivemem $Version" -or $Version -notmatch '^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$') {
    throw 'Release tag and binary version must match'
}
$destination = (New-Item -ItemType Directory -Path $Output -Force).FullName
$packageName = "aivemem-$Version-$platform-$architecture"
$scratch = New-Item -ItemType Directory -Path (Join-Path $destination ('stage-' + [Guid]::NewGuid().ToString('N')))
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
try {
    $package = New-Item -ItemType Directory -Path (Join-Path $scratch.FullName $packageName)
    $executable = if ($platform -eq 'windows') { 'aivemem.exe' } else { 'aivemem' }
    $packagedBinary = Join-Path $package.FullName $executable
    Copy-Item -LiteralPath $binaryFile.FullName -Destination $packagedBinary
    Copy-Item -LiteralPath (Join-Path $repo 'README.md'), (Join-Path $repo 'config.example.toml') -Destination $package.FullName
    Copy-Item -LiteralPath (Join-Path $repo 'docs'), (Join-Path $repo 'examples') -Destination $package.FullName -Recurse
    & (Join-Path $PSScriptRoot 'copy-licenses.ps1') -Output $package.FullName
    if ($platform -eq 'windows') {
        $archive = Join-Path $destination "$packageName.zip"
        Compress-Archive -LiteralPath $package.FullName -DestinationPath $archive -Force
    } else {
        $archive = Join-Path $destination "$packageName.tar.gz"
        chmod 0755 $packagedBinary
        if ($LASTEXITCODE -ne 0) { throw 'Could not mark the binary executable' }
        tar -czf $archive -C $scratch.FullName $packageName
        if ($LASTEXITCODE -ne 0) { throw 'Release archive failed' }
    }
    $hash = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant()
    $checksum = "$hash  $([IO.Path]::GetFileName($archive))`n"
    [IO.File]::WriteAllText("$archive.sha256", $checksum, [Text.Encoding]::ASCII)
    $archive
} finally {
    $resolvedScratch = (Resolve-Path -LiteralPath $scratch.FullName).Path
    if ((Split-Path -Parent $resolvedScratch) -ne $destination -or (Split-Path -Leaf $resolvedScratch) -notmatch '^stage-[a-f0-9]{32}$') {
        throw 'Unexpected package staging directory'
    }
    Remove-Item -LiteralPath $resolvedScratch -Recurse -Force
}
