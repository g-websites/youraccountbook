param(
    [string]$Version = "",
    [ValidateSet('debug', 'release')]
    [string]$Channel = 'debug'
)
# 只为你记账 2.0 · Android 移动端离线构建脚本（不依赖 Gradle / Android Studio）
# 依赖：D:\Android\sdk（platforms/android-34、build-tools/34.0.0）与 JDK 21
#   debug  ：只为你记账-debug-<版本>.apk（debug.keystore 签名）
#   release：只为你记账-release-<版本>.apk（正式签名，读取 keystore.properties：环境变量 ACCOUNTBOOK_KEYSTORE_PROPERTIES / mobile-app / D:\psoftware\keystoreManager\data\youraccountbook
#            沿用 PC 端验收通过的最后一个版本号；只有收到明确的发行指令后才允许执行）
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

# 版本号默认与 PC 端保持完全一致（读取 pc-app/wails.json 的 info.productVersion）
if (-not $Version) {
    $pcWails = Join-Path (Split-Path -Parent $root) "pc-app\wails.json"
    if (Test-Path $pcWails) {
        try { $Version = (Get-Content -LiteralPath $pcWails -Raw -Encoding UTF8 | ConvertFrom-Json).info.productVersion } catch { $Version = "" }
    }
    if (-not $Version) { $Version = "2.0.0" }
}
$verParts = @(($Version -split '[^0-9]+') | Where-Object { $_ -ne '' } | ForEach-Object { [int]$_ })
while ($verParts.Count -lt 3) { $verParts += 0 }
$versionCode = $verParts[0] * 10000 + $verParts[1] * 100 + $verParts[2]

$sdk = "D:\Android\sdk"
if (-not (Test-Path $sdk)) { $sdk = $env:ANDROID_HOME }
$bt = Join-Path $sdk "build-tools\34.0.0"
$androidJar = Join-Path $sdk "platforms\android-34\android.jar"
$jdkCandidates = @("D:\software\java\java17", "D:\newsoft\jdk-21.0.12.1", $env:JAVA_HOME)
$jdk = $jdkCandidates | Where-Object { $_ -and (Test-Path (Join-Path $_ "bin\javac.exe")) } | Select-Object -First 1
if (-not $jdk) { throw "缺少 JDK（需要 JDK 17+）" }
$javac = Join-Path $jdk "bin\javac.exe"
# JDK 8 编译器生成的字节码与 d8 34.0.0 兼容性最好（android.jar 作为 bootclasspath）
if (Test-Path "D:\newsoft\java8\bin\javac.exe") { $javac = "D:\newsoft\java8\bin\javac.exe" }
$env:JAVA_HOME = $jdk
$env:PATH = "$jdk\bin;$env:PATH"
$keytool = Join-Path $jdk "bin\keytool.exe"
$aapt2 = Join-Path $bt "aapt2.exe"
$d8 = Join-Path $bt "d8.bat"
$zipalign = Join-Path $bt "zipalign.exe"
$apksigner = Join-Path $bt "apksigner.bat"

foreach ($f in @($androidJar, $aapt2, $d8, $zipalign, $apksigner, $javac)) {
    if (-not (Test-Path $f)) { throw "缺少构建工具：$f" }
}

$build = Join-Path $root "build"
$gen = Join-Path $build "gen"
$classes = Join-Path $build "classes"
$dexDir = Join-Path $build "dex"
$outDir = Join-Path $root "dist"
New-Item -ItemType Directory -Force -Path $build, $outDir | Out-Null
foreach ($d in @($gen, $classes, $dexDir)) {
    if (Test-Path $d) { Remove-Item -Recurse -Force $d }
    New-Item -ItemType Directory -Force -Path $d | Out-Null
}

$srcManifest = Join-Path $root "app\src\main\AndroidManifest.xml"
$resDir = Join-Path $root "app\src\main\res"
$assetsDir = Join-Path $root "app\src\main\assets"
$srcDir = Join-Path $root "app\src\main\java"

# 调试测试包使用独立包名 / 应用名 / FileProvider authority，可与正式包同时安装且数据隔离
if ($Channel -eq 'debug') {
    $testPackage = "com.xiaoxiao.accountbook.test"
    $manifestText = [System.IO.File]::ReadAllText($srcManifest, [System.Text.Encoding]::UTF8)
    $manifestText = $manifestText.Replace('package="com.xiaoxiao.accountbook"', "package=`"$testPackage`"")
    $manifestText = $manifestText.Replace('android:authorities="com.xiaoxiao.accountbook.files"', "android:authorities=`"$testPackage.files`"")
    $manifestText = $manifestText.Replace('android:label="只为你记账"', 'android:label="只为你记账测试"')
    if (-not $manifestText.Contains("package=`"$testPackage`"") -or -not $manifestText.Contains("android:authorities=`"$testPackage.files`"")) {
        throw "生成测试包清单失败：未匹配到包名或 FileProvider authority"
    }
    $manifest = Join-Path $build "AndroidManifest-debug.xml"
    [System.IO.File]::WriteAllText($manifest, $manifestText, (New-Object System.Text.UTF8Encoding($false)))
    Write-Host "测试包独立包名：$testPackage（可与正式包同时安装）"
} else {
    $manifest = $srcManifest
}

# 资源暂存：把版本号注入前端页面，保证 App 内「关于」显示的版本与 PC 端一致
$stageAssets = Join-Path $build "assets-stage"
if (Test-Path $stageAssets) { Remove-Item -Recurse -Force $stageAssets }
Copy-Item $assetsDir $stageAssets -Recurse -Force
Get-ChildItem $stageAssets -Recurse -File | Where-Object { $_.Extension -in '.html', '.js', '.css', '.json' } | ForEach-Object {
    $text = [System.IO.File]::ReadAllText($_.FullName, [System.Text.Encoding]::UTF8)
    if ($text.Contains('__APP_VERSION__')) {
        $text = $text.Replace('__APP_VERSION__', $Version)
        [System.IO.File]::WriteAllText($_.FullName, $text, (New-Object System.Text.UTF8Encoding($false)))
    }
}
Write-Host "版本：$Version（与 PC 端一致，versionCode=$versionCode）"

Write-Host "1/6 编译资源（$Channel 通道）..."
$resZip = Join-Path $build "res.zip"
if (Test-Path $resZip) { Remove-Item -Force $resZip }
& $aapt2 compile --dir $resDir -o $resZip
if ($LASTEXITCODE -ne 0) { throw "aapt2 compile 失败" }

Write-Host "2/6 链接资源与清单..."
$unsigned = Join-Path $build "unsigned.apk"
if (Test-Path $unsigned) { Remove-Item -Force $unsigned }
& $aapt2 link -o $unsigned -I $androidJar --manifest $manifest --java $gen --min-sdk-version 26 --target-sdk-version 34 --version-code $versionCode --version-name $Version --auto-add-overlay $resZip
if ($LASTEXITCODE -ne 0) { throw "aapt2 link 失败" }

Write-Host "3/6 编译 Java..."
$javaFiles = @()
$javaFiles += (Get-ChildItem $gen -Recurse -Filter *.java | ForEach-Object { $_.FullName })
$javaFiles += (Get-ChildItem $srcDir -Recurse -Filter *.java | ForEach-Object { $_.FullName })
$argFile = Join-Path $build "sources.txt"
$javaFiles | ForEach-Object { '"' + ($_ -replace '\\', '/') + '"' } | Set-Content -LiteralPath $argFile -Encoding ascii
& $javac -encoding UTF-8 -source 1.8 -target 1.8 -bootclasspath $androidJar -d $classes "@$argFile" 2>&1 | ForEach-Object { if ("$_" -notmatch '^注|^Note') { Write-Host "$_" } }
if ($LASTEXITCODE -ne 0) { throw "javac 编译失败（exit $LASTEXITCODE）" }
if (-not (Test-Path (Join-Path $classes "com\xiaoxiao\accountbook\MainActivity.class")) -or -not (Test-Path (Join-Path $classes "com\xiaoxiao\accountbook\SyncClient.class"))) { throw "javac 失败：缺少核心类" }

Write-Host "4/6 生成 classes.dex..."
$classFiles = Get-ChildItem $classes -Recurse -Filter *.class | ForEach-Object { $_.FullName }
$d8Args = @('--lib', $androidJar, '--min-api', '26')
if ($Channel -eq 'release') { $d8Args += '--release' }
$d8Args += @('--output', $dexDir) + $classFiles
& $d8 @d8Args
if (-not (Test-Path (Join-Path $dexDir "classes.dex"))) { throw "d8 失败" }

Write-Host "5/6 打包 APK..."
Copy-Item $unsigned (Join-Path $build "unaligned.apk") -Force
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
$zip = [System.IO.Compression.ZipFile]::Open((Join-Path $build "unaligned.apk"), [System.IO.Compression.ZipArchiveMode]::Update)
$dexBytes = [System.IO.File]::ReadAllBytes((Join-Path $dexDir "classes.dex"))
$entry = $zip.CreateEntry("classes.dex", [System.IO.Compression.CompressionLevel]::Optimal)
$es = $entry.Open()
$es.Write($dexBytes, 0, $dexBytes.Length)
$es.Close()
# 手动写入 assets（aapt2 在 Windows 上 -A 会写入反斜杠路径，WebView 无法读取）
Get-ChildItem $stageAssets -Recurse -File | ForEach-Object {
    $rel = $_.FullName.Substring($stageAssets.Length).TrimStart('\', '/') -replace '\\', '/'
    $ae = $zip.CreateEntry("assets/$rel", [System.IO.Compression.CompressionLevel]::Optimal)
    $stream = $ae.Open()
    $bytes = [System.IO.File]::ReadAllBytes($_.FullName)
    $stream.Write($bytes, 0, $bytes.Length)
    $stream.Close()
}
$zip.Dispose()

$aligned = Join-Path $build "aligned.apk"
if (Test-Path $aligned) { Remove-Item -Force $aligned }
& $zipalign -f 4 (Join-Path $build "unaligned.apk") $aligned
if ($LASTEXITCODE -ne 0) { throw "zipalign 失败" }

if ($Channel -eq 'release') {
    # 正式签名配置查找顺序：环境变量 ACCOUNTBOOK_KEYSTORE_PROPERTIES -> 项目根 mobile-app/keystore.properties
    # -> 外部证书管理器 D:\psoftware\keystoreManager\data\youraccountbook\keystore.properties
    $propsCandidates = @()
    if ($env:ACCOUNTBOOK_KEYSTORE_PROPERTIES) { $propsCandidates += $env:ACCOUNTBOOK_KEYSTORE_PROPERTIES }
    $propsCandidates += (Join-Path $root "keystore.properties")
    $propsCandidates += "D:\psoftware\keystoreManager\data\youraccountbook\keystore.properties"
    $propsPath = $propsCandidates | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
    if (-not $propsPath) { throw "缺少正式版签名配置，已查找：$($propsCandidates -join '；')" }
    $props = @{}
    Get-Content -LiteralPath $propsPath -Encoding UTF8 | ForEach-Object {
        $line = $_.Trim()
        if ($line -and -not $line.StartsWith('#')) {
            $idx = $line.IndexOf('=')
            if ($idx -gt 0) { $props[$line.Substring(0, $idx).Trim()] = $line.Substring($idx + 1).Trim() }
        }
    }
    foreach ($k in @('storeFile', 'storePassword', 'keyAlias', 'keyPassword')) {
        if (-not $props[$k]) { throw "keystore.properties 缺少 $k（$propsPath）" }
    }
    # storeFile 为相对路径时相对于 keystore.properties 所在目录解析
    $keystore = $props['storeFile']
    if (-not [System.IO.Path]::IsPathRooted($keystore)) { $keystore = Join-Path (Split-Path -Parent $propsPath) $keystore }
    if (-not (Test-Path -LiteralPath $keystore)) { throw "找不到正式版签名文件：$keystore" }
    Write-Host "正式签名配置：$propsPath"
    $signArgs = @('--ks', $keystore, '--ks-key-alias', $props['keyAlias'], '--ks-pass', "pass:$($props['storePassword'])", '--key-pass', "pass:$($props['keyPassword'])")
} else {
    $keystore = Join-Path $env:USERPROFILE ".android\debug.keystore"
    if (-not (Test-Path $keystore)) {
        New-Item -ItemType Directory -Force -Path (Split-Path $keystore) | Out-Null
        & $keytool -genkeypair -keystore $keystore -alias androiddebugkey -storepass android -keypass android -keyalg RSA -keysize 2048 -validity 10000 -dname "CN=Android Debug,O=Android,C=US" | Out-Null
    }
    $signArgs = @('--ks', $keystore, '--ks-key-alias', 'androiddebugkey', '--ks-pass', 'pass:android', '--key-pass', 'pass:android')
}

$apkName = "只为你记账-$Channel-$Version.apk"
$apkOut = Join-Path $outDir $apkName
if (Test-Path $apkOut) { Remove-Item -Force $apkOut }
& $apksigner sign @signArgs --out $apkOut $aligned
if ($LASTEXITCODE -ne 0) { throw "apksigner 签名失败" }

Write-Host "6/6 校验签名..."
& $apksigner verify --print-certs $apkOut | Select-Object -First 3
Write-Host "构建完成：$apkOut"