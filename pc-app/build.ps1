param(
    [ValidateSet('debug', 'release')]
    [string]$Channel = 'debug',
    # 仅 debug 通道可用：把版本号最后一位 +1（如 2.0.0 -> 2.0.1）
    [switch]$Bump
)

# 只为你记账 2.0 · 打包脚本
#   debug  ：开发版本  只为你记账-debug-<版本>.exe，开发阶段每次迭代只升级最后一位数字（配合 -Bump）
#   release：发行版本  只为你记账-release-<版本>.exe，沿用开发验收通过的最后一个版本号；
#            只有收到明确的发行指令后才允许执行，不允许同时 -Bump。
# 注意：不使用 wails build -clean，避免清空 build\bin 下的 data / config / logs（绿色便携数据目录）。

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

if ($Channel -eq 'release' -and $Bump) {
    throw '发行版本沿用开发验收通过的最后一个版本号，不允许在 release 时升级版本号。'
}

# ---------- 版本号（唯一来源：wails.json 的 info.productVersion） ----------
$wailsJsonPath = Join-Path $root 'wails.json'
$indexPath = Join-Path $root 'frontend\index.html'
$wailsJson = Get-Content -Raw -Encoding UTF8 $wailsJsonPath
if ($wailsJson -notmatch '"productVersion"\s*:\s*"(\d+)\.(\d+)\.(\d+)"') {
    throw '无法从 wails.json 读取 info.productVersion'
}
$major = [int]$Matches[1]
$minor = [int]$Matches[2]
$patch = [int]$Matches[3]
if ($Bump) { $patch++ }
$version = "$major.$minor.$patch"

if ($Bump) {
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    $wailsJson = $wailsJson -replace '("productVersion"\s*:\s*")[^"]+(")', "`${1}$version`${2}"
    [System.IO.File]::WriteAllText($wailsJsonPath, $wailsJson, $utf8NoBom)

    $index = Get-Content -Raw -Encoding UTF8 $indexPath
    $index = $index -replace '<span class="version-tag">v[^<]*</span>', "<span class=`"version-tag`">v$version</span>"
    $index = $index -replace 'app\.js\?v=[^"]*', "app.js?v=$version"
    [System.IO.File]::WriteAllText($indexPath, $index, $utf8NoBom)
    Write-Host "版本号已升级为 v$version（wails.json / index.html 已同步）"
}

# ---------- 工具链定位 ----------
$goExe = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $goExe) {
    $candidate = 'C:\Users\gzw\AppData\Local\Programs\Go\bin\go.exe'
    if (Test-Path $candidate) { $goExe = $candidate }
}
$wailsExe = (Get-Command wails -ErrorAction SilentlyContinue).Source
if (-not $wailsExe) {
    $candidate = Join-Path $env:USERPROFILE 'go\bin\wails.exe'
    if (Test-Path $candidate) { $wailsExe = $candidate }
}
if (-not $goExe -or -not (Test-Path $goExe)) { throw '未找到 go.exe，请确认 Go 已安装并在 PATH 中。' }
if (-not $wailsExe -or -not (Test-Path $wailsExe)) { throw '未找到 wails.exe，请确认已执行 go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0。' }

$env:PATH = "$(Split-Path -Parent $goExe);$env:PATH"
if (-not $env:GOPROXY) { $env:GOPROXY = 'https://goproxy.cn,direct' }

# ---------- 构建前检查：应用是否正在运行 ----------
$binDir = Join-Path $root 'build\bin'
$running = @()
try {
    $running = Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $_.ExecutablePath -and $_.ExecutablePath.StartsWith($binDir, [System.StringComparison]::OrdinalIgnoreCase)
    }
} catch { }
if ($running.Count -gt 0) {
    $pids = ($running | ForEach-Object { $_.ProcessId }) -join ', '
    throw "请先退出正在运行的只为你记账（PID: $pids）后再构建。"
}

# ---------- 构建（不加 -clean，保护 build\bin 下的运行期数据） ----------
Write-Host "开始构建：$Channel 通道，版本 v$version ..."
Push-Location $root
try {
    & $wailsExe build
    if ($LASTEXITCODE -ne 0) { throw "wails build 失败（exit $LASTEXITCODE）" }
} finally {
    Pop-Location
}

$built = Join-Path $binDir '只为你记账.exe'
if (-not (Test-Path $built)) { throw "未找到构建产物：$built" }

$targetName = "只为你记账-$Channel-$version.exe"
$target = Join-Path $binDir $targetName
if (Test-Path $target) { Remove-Item -LiteralPath $target -Force }
Move-Item -LiteralPath $built -Destination $target

Write-Host "构建完成：$target"