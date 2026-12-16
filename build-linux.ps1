param(
    [ValidateSet("amd64", "arm64")]
    [string]$Arch = "amd64",
    [string]$OutputDir = (Join-Path $PSScriptRoot "dist")
)

$ErrorActionPreference = "Stop"
$outputDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDir)
New-Item -ItemType Directory -Force -Path $outputDir | Out-Null
if ((Get-Item -LiteralPath $outputDir -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
    throw "Use a regular directory for build output."
}

$builds = @(
    @{ OS = "windows"; Arch = "amd64"; Name = "purecho-go-windows-amd64.exe" },
    @{ OS = "linux"; Arch = $Arch; Name = "purecho-go-linux-$Arch" }
)

# Refuse to replace a folder already configured for deployment.
function Assert-PackageReplaceable([string]$packageDir) {
    if (-not (Test-Path -LiteralPath $packageDir)) {
        return
    }
    $package = Get-Item -LiteralPath $packageDir -Force
    if (-not $package.PSIsContainer -or ($package.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw "Cannot replace '$packageDir'. Use -OutputDir for a fresh build."
    }
    if (Test-Path -LiteralPath (Join-Path $packageDir ".env")) {
        throw "'$packageDir' already contains .env. Use -OutputDir for a fresh build."
    }
    $knownFiles = @(".env.example", "templates", "static", "data",
        "purecho-go-windows-amd64.exe", "purecho-go-linux-amd64", "purecho-go-linux-arm64")
    $unexpected = Get-ChildItem -LiteralPath $packageDir -Force | Where-Object { $_.Name -notin $knownFiles } | Select-Object -First 1
    $link = Get-ChildItem -LiteralPath $packageDir -Force -Recurse -Attributes ReparsePoint | Select-Object -First 1
    if ($unexpected -or $link) {
        throw "'$packageDir' contains local files or links. Use -OutputDir for a fresh build."
    }
    $dataDir = Join-Path $packageDir "data"
    if (Test-Path -LiteralPath $dataDir) {
        if (-not (Test-Path -LiteralPath $dataDir -PathType Container) -or
            ((Get-Item -LiteralPath $dataDir -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) -or
            ($null -ne (Get-ChildItem -LiteralPath $dataDir -Force | Select-Object -First 1))) {
            throw "Cannot replace '$packageDir' because its data directory is in use. Use -OutputDir for a fresh build."
        }
    }
}

function Get-DirectChild([string]$directory, [string]$name) {
    $parent = [IO.Path]::GetFullPath($directory)
    if ($parent.Length -gt [IO.Path]::GetPathRoot($parent).Length) {
        $parent = $parent.TrimEnd([char[]]"\/")
    }
    $path = [IO.Path]::GetFullPath((Join-Path $parent $name))
    if ([IO.Path]::GetDirectoryName($path) -ne $parent) {
        throw "Build path '$path' is outside its intended directory."
    }
    return $path
}

foreach ($build in $builds) {
    Assert-PackageReplaceable (Get-DirectChild $outputDir "$($build.OS)-$($build.Arch)")
}

$savedEnv = @{}
foreach ($name in @("CGO_ENABLED", "GOOS", "GOARCH")) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
}

$stage = Get-DirectChild $outputDir (".build-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $stage | Out-Null
$keepStage = $false
Push-Location -LiteralPath $PSScriptRoot
try {
    foreach ($build in $builds) {
        $env:CGO_ENABLED = "0"
        $env:GOOS = $build.OS
        $env:GOARCH = $build.Arch
        $packageDir = Get-DirectChild $stage "$($build.OS)-$($build.Arch)"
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
    }

    foreach ($build in $builds) {
        $name = "$($build.OS)-$($build.Arch)"
        $packageDir = Get-DirectChild $outputDir $name
        $stagedPackage = Get-DirectChild $stage $name
        $previousPackage = Get-DirectChild $stage "previous-$name"
        Assert-PackageReplaceable $packageDir
        if (Test-Path -LiteralPath $packageDir) {
            Move-Item -LiteralPath $packageDir -Destination $previousPackage
        }
        try {
            Move-Item -LiteralPath $stagedPackage -Destination $packageDir
        } catch {
            if (Test-Path -LiteralPath $previousPackage) {
                $keepStage = $true
                Move-Item -LiteralPath $previousPackage -Destination $packageDir
                $keepStage = $false
            }
            throw
        }
        Write-Output "Packaged $packageDir"
    }
} finally {
    Pop-Location
    foreach ($name in $savedEnv.Keys) {
        [Environment]::SetEnvironmentVariable($name, $savedEnv[$name], "Process")
    }
    if (-not $keepStage) {
        $safeStage = Get-DirectChild $outputDir ([IO.Path]::GetFileName($stage))
        Remove-Item -LiteralPath $safeStage -Recurse -Force
    }
}
