#requires -Version 7.0
[CmdletBinding(DefaultParameterSetName='Local')]
param(
    [Parameter(ParameterSetName='Local')]
    [Parameter(Mandatory,ParameterSetName='Publish')]
    [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z]+(?:[.-][0-9A-Za-z]+)*)?$')]
    [string]$Version = '0.1.1',
    [Parameter(Mandatory,ParameterSetName='Publish')][switch]$Publish,
    [Parameter(Mandatory,ParameterSetName='Sync')][switch]$SyncOnly
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot
$tag = "v$Version"

function Invoke-ReleaseGit {
    $output = git @args
    if ($LASTEXITCODE) { throw "Git 操作失败 $($args[0])" }
    $output
}

Push-Location $repo
try {
    # 只向 Forgejo 推送，后续同步和发布由服务器完成。
    if ($Publish -or $SyncOnly) {
        if ((Invoke-ReleaseGit branch --show-current) -ne 'main' -or (Invoke-ReleaseGit status --porcelain)) {
            throw '请先在 main 分支提交待发布的改动'
        }
        $refs = @('HEAD:refs/heads/main')
        if ($Publish) {
            $head = Invoke-ReleaseGit rev-parse HEAD
            if (!(Invoke-ReleaseGit tag --list $tag)) { Invoke-ReleaseGit tag $tag $head }
            if ((Invoke-ReleaseGit rev-list -1 $tag) -ne $head) { throw '该版本号已用于其他提交' }
            $refs += "refs/tags/$tag"
        }
        Invoke-ReleaseGit push --atomic origin @refs
        Write-Host '已推送到 origin。请在 GitHub Actions 查看镜像同步后的构建状态。'
        return
    }

    $release = Join-Path $repo "releases/$tag"
    $zip = "CheckinPulse-$tag-windows-x64.zip"
    $work = Join-Path ([IO.Path]::GetTempPath()) ("CheckinPulse-dist-" + [guid]::NewGuid().ToString('N'))
    & "$PSScriptRoot/build-desktop.ps1" -Destination $work -Version $Version -Test
    $null = New-Item -ItemType Directory -Path $release -Force
    Copy-Item "$work/CheckinPulse.exe" -Destination $release -Force
    Compress-Archive -Path "$work/*.exe" -DestinationPath "$release/$zip" -Force
    $sums = foreach ($name in 'CheckinPulse.exe', $zip) {
        "$((Get-FileHash "$release/$name").Hash.ToLowerInvariant())  $name"
    }
    $sums | Set-Content "$release/SHA256SUMS.txt" -Encoding ascii
    Write-Host "本地发布目录 $release"
} finally {
    Pop-Location
}
