#requires -Version 7.0
[CmdletBinding(DefaultParameterSetName='Local')]
param(
    [Parameter(ParameterSetName='Local')]
    [Parameter(Mandatory,ParameterSetName='Publish')]
    [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+$')]
    [string]$Version = '0.1.0',
    [Parameter(Mandatory,ParameterSetName='Publish')][switch]$Publish,
    [Parameter(Mandatory,ParameterSetName='Sync')][switch]$SyncOnly
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot
$tag = "v$Version"
$release = Join-Path $repo "releases/$tag"
$zip = "CheckinPulse-$tag-windows-x64.zip"
$files = @('CheckinPulse.exe', $zip, 'SHA256SUMS.txt')

function Invoke-ReleaseGit {
    $output = git @args
    if ($LASTEXITCODE) { throw "Git 操作失败 $($args[0])" }
    $output
}

function Get-ReleaseTarget([string]$remote) {
    $url = Invoke-ReleaseGit remote get-url --push $remote
    if ($url -notmatch '^https://([a-zA-Z0-9.-]+(?::[0-9]+)?)/([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+)\.git$') {
        throw "$remote 应使用不含凭据的 HTTPS 仓库地址，后缀为 .git"
    }
    $server, $path = $Matches[1], $Matches[2]
    $github = $remote -eq 'github'
    if ($github -and $server -ne 'github.com') { throw '请检查 github 远端' }
    $base = if ($github) { 'https://api.github.com' } else { "https://$server/api/v1" }
    $auth = @{'User-Agent'='CheckinPulse-release'}
    if ($Publish) {
        $cred = "url=$url`n`n" | git credential fill
        if ($LASTEXITCODE) { throw "$remote 未登录" }
        $username = ($cred | Where-Object { $_ -like 'username=*' }).Substring(9)
        $password = ($cred | Where-Object { $_ -like 'password=*' }).Substring(9)
        if ($github) {
            $auth.Authorization = "Bearer $password"
        } else {
            $auth.Authorization = 'Basic ' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes("${username}:$password"))
        }
    }
    @{Remote=$remote; Github=$github; Path=$path; Headers=$auth; Api="$base/repos/$path"}
}

function Publish-ReleaseAssets($target) {
    $api = "$($target.Api)/releases"
    $options = @{Headers=$target.Headers; TimeoutSec=180; MaximumRedirection=0; HttpVersion='1.1'; DisableKeepAlive=$true}
    $item = Invoke-RestMethod @options -Uri "$api/tags/$tag" -SkipHttpErrorCheck -StatusCodeVariable code
    if ($code -eq 404) {
        $data = @{
            tag_name=$tag; name="CheckinPulse $tag"; target_commitish='main'
            body="Windows 10/11 x64 · 下载 CheckinPulse.exe 可直接运行。ZIP 包另含命令行工具。需要 Microsoft Edge WebView2。SHA256SUMS.txt 用于校验下载文件。"
        } | ConvertTo-Json
        $item = Invoke-RestMethod @options -Uri $api -Method Post -ContentType 'application/json; charset=utf-8' -Body $data
    } elseif ($code -ne 200) { throw "无法查询 $($target.Remote) Release (HTTP $code)" }
    if (!$item.id -or $item.tag_name -ne $tag) { throw '版本信息不匹配' }
    foreach ($name in $files) {
        $file = Get-Item -LiteralPath (Join-Path $release $name)
        $existing = $item.assets | Where-Object name -eq $name
        if ($existing) {
            if ($existing.size -ne $file.Length -or ($existing.digest -and $existing.digest -ne "sha256:$((Get-FileHash $file.FullName).Hash)")) {
                throw "远端已存在不同的 $name，请使用新版本号"
            }
            continue
        }
        $path = "releases/$($item.id)/assets?name=$name"
        if ($target.Github) {
            $uri = "https://uploads.github.com/repos/$($target.Path)/$path"
            $asset = Invoke-RestMethod @options -Uri $uri -Method Post -InFile $file.FullName -ContentType 'application/octet-stream'
        } else {
            $asset = Invoke-RestMethod @options -Uri "$($target.Api)/$path" -Method Post -Form @{attachment=$file}
        }
        if ($asset.size -ne $file.Length) { throw "$name 上传校验失败" }
        Write-Host "$($target.Remote) 已上传 $name"
    }
    Write-Host $item.html_url
}

Push-Location $repo
try {
    if ($Publish -or $SyncOnly) {
        if ((Invoke-ReleaseGit branch --show-current) -ne 'main' -or (Invoke-ReleaseGit status --porcelain)) {
            throw '请先在 main 分支提交待发布的改动'
        }
        $head = Invoke-ReleaseGit rev-parse HEAD
        $targets = foreach ($remote in 'origin','github') { Get-ReleaseTarget $remote }
    }
    if (!$SyncOnly) {
        $stamp = Join-Path $release 'commit.txt'
        if ($Publish -and (Test-Path $stamp) -and (Get-Content $stamp -TotalCount 1) -eq $head) {
            foreach ($name in $files) {
                $expected = (Get-Content $stamp)[1 + $files.IndexOf($name)]
                if ((Get-FileHash (Join-Path $release $name)).Hash -ne $expected) { throw "$name 已变更" }
            }
        } else {
            $work = Join-Path ([IO.Path]::GetTempPath()) ("CheckinPulse-dist-" + [guid]::NewGuid().ToString('N'))
            & "$PSScriptRoot/build-desktop.ps1" -Destination $work -Version $Version -Test
            $null = New-Item -ItemType Directory -Path $release -Force
            Copy-Item "$work/CheckinPulse.exe" -Destination $release -Force
            Compress-Archive -Path "$work/*.exe" -DestinationPath "$release/$zip" -Force
            $sums = foreach ($name in $files[0..1]) {
                "$((Get-FileHash "$release/$name").Hash.ToLowerInvariant())  $name"
            }
            $sums | Set-Content "$release/SHA256SUMS.txt" -Encoding ascii
            if ($Publish) {
                $hashes = foreach ($name in $files) { (Get-FileHash "$release/$name").Hash }
                @($head) + $hashes | Set-Content $stamp -Encoding ascii
            } elseif (Test-Path $stamp) {
                Remove-Item -LiteralPath $stamp
            }
        }
        Write-Host "本地发布目录 $release"
    }
    if ($Publish -or $SyncOnly) {
        if ((Invoke-ReleaseGit rev-parse HEAD) -ne $head -or (Invoke-ReleaseGit status --porcelain)) { throw '构建期间工作区发生变化' }
        $refs = @('HEAD:refs/heads/main')
        if ($Publish) {
            if (!(Invoke-ReleaseGit tag --list $tag)) { Invoke-ReleaseGit tag $tag $head }
            if ((Invoke-ReleaseGit rev-list -1 $tag) -ne $head) { throw '该版本号已用于其他提交' }
            $refs += "refs/tags/$tag"
        }
        foreach ($target in $targets) {
            Invoke-ReleaseGit push --atomic $target.Remote @refs
        }
        if ($Publish) {
            foreach ($target in $targets) { Publish-ReleaseAssets $target }
        }
    }
} finally {
    Pop-Location
}
