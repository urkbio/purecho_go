param(
    [ValidateSet("amd64", "arm64")]
    [string]$Arch = "amd64"
)

$ErrorActionPreference = "Stop"
$outputDir = Join-Path $PSScriptRoot "dist"

$builds = @(
    @{ OS = "windows"; Arch = "amd64"; Name = "purecho-go-windows-amd64.exe" },
    @{ OS = "linux"; Arch = $Arch; Name = "purecho-go-linux-$Arch" }
)

# Check both destinations before building. A package directory may already be
# in use as a deployment, with a database or backups in its data directory.
foreach ($build in $builds) {
    $packageDir = Join-Path $outputDir "$($build.OS)-$($build.Arch)"
    $dataDir = Join-Path $packageDir "data"
    if (Test-Path -LiteralPath $dataDir) {
        if (-not (Test-Path -LiteralPath $dataDir -PathType Container) -or
            ($null -ne (Get-ChildItem -LiteralPath $dataDir -Force | Select-Object -First 1))) {
            throw "Cannot package into '$packageDir' because '$dataDir' is not an empty directory. Move the existing data to a separate location before rebuilding."
        }
    }
}

$savedEnv = @{}
foreach ($name in @("CGO_ENABLED", "GOOS", "GOARCH")) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
}

Push-Location -LiteralPath $PSScriptRoot
try {
    foreach ($build in $builds) {
        $env:CGO_ENABLED = "0"
        $env:GOOS = $build.OS
        $env:GOARCH = $build.Arch
        $packageDir = Join-Path $outputDir "$($build.OS)-$($build.Arch)"
        New-Item -ItemType Directory -Force -Path $packageDir | Out-Null
        $outputPath = Join-Path $packageDir $build.Name
        go build -trimpath -o $outputPath .
        if ($LASTEXITCODE -ne 0) {
            throw "Go build failed for $($build.OS)/$($build.Arch) (exit code $LASTEXITCODE)."
        }

        Copy-Item -LiteralPath (Join-Path $PSScriptRoot ".env.example") -Destination $packageDir -Force
        foreach ($assetDir in @("templates", "static")) {
            Copy-Item -LiteralPath (Join-Path $PSScriptRoot $assetDir) -Destination $packageDir -Recurse -Force
        }
        New-Item -ItemType Directory -Force -Path (Join-Path $packageDir "data") | Out-Null
        Write-Output "Packaged $packageDir"
    }
} finally {
    Pop-Location
    foreach ($name in $savedEnv.Keys) {
        [Environment]::SetEnvironmentVariable($name, $savedEnv[$name], "Process")
    }
}
