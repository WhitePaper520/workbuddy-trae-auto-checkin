#requires -Version 7.0
[CmdletBinding(DefaultParameterSetName = 'Build')]
param(
    [Parameter(Mandatory, ParameterSetName = 'Build')][string]$Destination,
    [Parameter(ParameterSetName = 'Build')][ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z]+(?:[.-][0-9A-Za-z]+)*)?$')][string]$Version = '0.1.1',
    [string]$Scratch = [IO.Path]::GetTempPath(),
    [Parameter(ParameterSetName = 'Build')][switch]$Test,
    [Parameter(ParameterSetName = 'Build')][switch]$LocalPreview,
    [Parameter(Mandatory, ParameterSetName = 'UI')][switch]$FrontendOnly
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot
$out = if (!$FrontendOnly) { [IO.Path]::GetFullPath($Destination, $PWD.Path) }
$work = Join-Path ([IO.Path]::GetFullPath($Scratch, $PWD.Path)) ("CheckinPulse-" + [guid]::NewGuid().ToString('N'))

if (!$IsWindows -or ($out -and (Test-Path -LiteralPath $out))) {
    throw '需要 Windows 和全新的输出目录'
}
foreach ($path in $out, $work) {
    if (!$path) { continue }
    if ($path.StartsWith("$repo\", [StringComparison]::OrdinalIgnoreCase) -or $path -eq $repo) {
        throw '请使用仓库外输出目录'
    }
}

function Assert-Build {
    if ($LASTEXITCODE -ne 0) { throw "构建失败 (exit=$LASTEXITCODE)" }
}

$previous = $env:TEMP, $env:TMP
Push-Location $repo
try {
    if (!$FrontendOnly -and ((go env GOOS) -ne 'windows' -or (go env GOARCH) -ne 'amd64')) {
        throw '当前仅支持 Windows x64 构建'
    }
    $null = New-Item -ItemType Directory -Path $work
    $env:TEMP = $env:TMP = $work

    $dirs = @(
        'Frontend',
        'Frontend/public',
        'Go',
        'Go/internal/core',
        'Go/internal/workbuddy',
        'Go/internal/trae',
        'Go/cmd/checkinpulse',
        'Go/cmd/checkinpulse/assets',
        'Go/cmd/checkinpulse-cli'
    )
    foreach ($dir in $dirs) {
        $srcDir = Join-Path $repo "src/$dir"
        if (!(Test-Path -LiteralPath $srcDir)) { continue }
        $target = Join-Path $work $dir
        $null = [IO.Directory]::CreateDirectory($target)
        Get-ChildItem -LiteralPath $srcDir -File | Where-Object {
            $_.Extension -in '.vue', '.ts', '.css', '.svg', '.html', '.json', '.go', '.mod', '.sum', '.mjs'
        } | Copy-Item -Destination $target
    }

    Set-Location "$work/Frontend"
    if (Test-Path -LiteralPath 'package-lock.json') {
        npm.cmd ci --no-audit --no-fund --prefer-offline
    } else {
        npm.cmd install --no-audit --no-fund
    }
    Assert-Build
    npm.cmd run build
    Assert-Build
    if ($FrontendOnly) {
        Write-Host "前端构建校验完成"
        return
    }

    node windows-resources.mjs "$work/Go/winres" $Version
    Assert-Build
    Set-Location "$work/Go"
    if (Test-Path -LiteralPath 'go.sum') {
        go mod download
        Assert-Build
        go mod verify
        Assert-Build
    } else {
        go mod tidy
        Assert-Build
    }

    foreach ($app in 'CheckinPulse', 'checkinpulse-cli') {
        $cmd = $app.ToLowerInvariant()
        go tool go-winres make --in "winres/$app.json" --arch amd64 --out "cmd/$cmd/rsrc"
        Assert-Build
    }
    $tags = 'desktop,production,wv2runtime.error'
    $flags = @('-tags', $tags)
    if (!$LocalPreview) { $flags += '-trimpath' }

    if ($Test) {
        go test @flags -v ./...
        Assert-Build
    }

    go build @flags -ldflags "-s -w -X main.version=$Version" -o "$work/checkinpulse-cli.exe" ./cmd/checkinpulse-cli
    Assert-Build
    go build @flags -ldflags "-s -w -H=windowsgui -X main.version=$Version" -o "$work/CheckinPulse.exe" ./cmd/checkinpulse
    Assert-Build
    foreach ($app in 'CheckinPulse', 'checkinpulse-cli') {
        if ((Get-Item -LiteralPath "$work/$app.exe").VersionInfo.ProductVersion -ne $Version) {
            throw "$app 缺少 Windows 版本资源"
        }
    }

    $null = New-Item -ItemType Directory -Path $out
    Copy-Item -LiteralPath "$work/CheckinPulse.exe", "$work/checkinpulse-cli.exe" -Destination $out
    Write-Host "CheckinPulse 构建完成: $out"
} finally {
    Pop-Location
    $env:TEMP, $env:TMP = $previous
    if ((Test-Path -LiteralPath $work) -and (Split-Path $work -Leaf) -match '^CheckinPulse-[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
    }
}
