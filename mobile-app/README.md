# 只为你记账 · Android 移动端（mobile-app）

原生 Java + WebView + SQLite 实现的 Android 应用（无 Gradle / AndroidX 依赖，可离线工具链构建），当前版本 **2.1.1**。仅包含：**资产台账、资产流水、明细账本、统计报表、业务配置**，并在「设置」内连接 PC 端配对同步。

## 功能

| Tab | 说明 |
|-----|------|
| 资产台账（含资产流水） | 总资产卡片、账户卡片；点击账户卡片进入该账户的资产流水（余额变动、原因、时间），可返回账户列表；支持新增账户、调整余额 / 类型 / 备注 |
| 明细账本 | 顶部仅保留关键词搜索 +「更多筛选」抽屉（月份 / 类型 / 分类，应用 / 重置）；收支汇总；记录按日期分组卡片展示，同日明细用分割线隔开；点击记录可编辑 / 删除 |
| 记一笔 | 底部导航正中间按钮，点击直接打开记账弹窗（支出 / 收入） |
| 统计报表 | 月报 / 年报，支出 / 收入 / 结余卡片，「收支渠道统计 / 收支分类统计」两个 Tab，4 个 SVG 环形饼图 |
| 设置 | 连接 PC 端（IP、端口、配对码、设备名）；已连接后展示地址、有效期、最近同步、待同步 / 失败 / 已同步计数，可立即同步、从 PC 初始化、断开连接；业务配置（支出 / 收入分类增删与保存）；关于 |

本地数据保存在 SQLite（`accountbook.db`），记账 / 改账 / 删账 / 资产变动会自动写入待同步队列并在已配对时静默推送。

## 连接 PC 端

1. PC 端「设置 → 移动端同步」开启同步通道，页面显示局域网地址、配对码（默认隐藏中间 4 位，点击小眼睛显示）与 5 分钟自动刷新倒计时。
2. 手机「设置 → 连接 PC 端」输入 PC 的 IP、端口（默认 `8765`）、6 位配对码与设备名，点击「连接 PC 端」。
3. 配对成功后 PC 端自动识别设备并立即刷新配对码；PC 端可调整新设备默认有效期（默认 7 天）以及单台设备的连接有效期，或断开连接。
4. 连接过期或被 PC 断开后，手机再次同步会提示重新配对。
5. 模拟器中访问宿主机 PC 使用 `10.0.2.2:8765`。

## 目录结构

```
mobile-app/
├── build-apk.ps1                                  # 离线构建脚本
├── keystore.properties.template                   # 正式签名配置模板（真实配置由证书管理器提供）
├── dist/                                          # 构建产物（不纳入 git）
└── app/src/main/
    ├── AndroidManifest.xml
    ├── res/drawable/ic_launcher.png
    ├── java/com/xiaoxiao/accountbook/
    │   ├── MainActivity.java                      # WebView 外壳 + JS 桥接 + 返回键处理
    │   ├── LocalApi.java                          # 本地 SQLite、业务路由、同步队列
    │   └── SyncClient.java                        # 配对、推送、快照、状态刷新
    └── assets/www/
        ├── index.html
        ├── style.css
        └── app.js
```

## 构建

```powershell
cd mobile-app
.\build-apk.ps1                 # 默认版本自动读取 pc-app/wails.json 的 productVersion（与 PC 端一致，当前 2.1.1）
.\build-apk.ps1 -Version 2.1.1  # 一般无需手动指定：升级 PC 版本后重新执行脚本即可同步
```

依赖：Android SDK `D:\Android\sdk`（`platforms/android-34`、`build-tools/34.0.0`）、JDK 17+（本机使用 `D:\software\java\java17`；脚本也兼容 `D:\newsoft\java8` + `D:\newsoft\jdk-21.0.12.1` 组合）、调试签名 `%USERPROFILE%\.android\debug.keystore`（脚本会自动生成）。脚本输出 `dist\只为你记账-<channel>-<版本>.apk`。

安装到模拟器 / 真机：

```powershell
& "D:\Android\sdk\platform-tools\adb.exe" -s emulator-5554 install -r "dist\只为你记账-release-2.1.1.apk"
& "D:\Android\sdk\platform-tools\adb.exe" -s emulator-5554 shell am start -n com.xiaoxiao.accountbook/.MainActivity
```

> 兼容说明：资产 / 流水 / 日期 / 统计卡片间距使用相邻元素的 margin 实现（不依赖旧版 WebView 不支持的 flex gap）；前端资源带版本号查询参数，WebView 禁用缓存并在启动时清理缓存，避免真机升级 APK 后仍加载旧版 CSS / JS。
>
> 说明：`build-apk.ps1` 不使用 `aapt2 -A` 打包 assets（Windows 下会写入反斜杠路径导致 WebView 找不到文件），而是在打包阶段用 ZipArchive 以正斜杠路径写入 `assets/www/*`。

## 同步协议（与 PC 端 `/sync/*` 一致）

| 接口 | 说明 |
|------|------|
| `POST /sync/handshake` | `{device_id, device_name, pairing_code}` → 返回 `device_token`、`expires_at` 等 |
| `POST /sync/push` | Bearer；批量推送待同步事件（≤200 条/批） |
| `GET /sync/status` | Bearer；同步后刷新 PC 端可能调整过的 `expires_at` |
| `GET /sync/snapshot` | Bearer；「从 PC 初始化」拉取明细 / 资产 / 流水 / 分类并覆盖本地 |

事件类型：`transaction.create / transaction.update / transaction.delete / asset.create / asset.balance_fix / asset.transfer`。401 表示连接过期或被断开，客户端会清除本地令牌并提示重新配对。

## 版本规范

- 版本号与 PC 端保持一致：`build-apk.ps1` 默认读取 `../pc-app/wails.json` 的 `info.productVersion`，APK 文件名、`versionName`、`versionCode`（2.1.1 → 20101）以及 App 内「关于 → 版本」同步更新；升级 PC 版本后直接重新执行脚本即可。
- 开发版本：`只为你记账-debug-<版本>.apk`，开发阶段只递增最后一位数字。
- 发行版本：`只为你记账-release-<版本>.apk`，仅在明确发行指令后生成。

## 正式版打包（发行版）

- 调试包：`pwsh -File build-apk.ps1` → `dist\只为你记账-debug-<版本>.apk`（debug.keystore 签名）。
- 正式版：`pwsh -File build-apk.ps1 -Channel release` → `dist\只为你记账-release-<版本>.apk`，沿用 `pc-app\wails.json` 的版本号，使用 `D:\psoftware\keystoreManager\data\youraccountbook\keystore\accountbook-release.jks` 正式签名（配置见同目录 `keystore.properties`；脚本依次查找 `ACCOUNTBOOK_KEYSTORE_PROPERTIES` 环境变量、`mobile-app\keystore.properties`、该管理器目录。后续升级包必须使用同一签名）。
- 当前正式版 2.1.1 本地产物为 `dist\只为你记账-release-2.1.1.apk`，GitHub Release 上传时重命名为 `youraccountbook-release-2.1.1.apk`。
- 只有收到明确的发行指令后才允许打正式版。

## 相关入口

- 仓库主页：<https://github.com/g-websites/youraccountbook>
- 最新正式版：<https://github.com/g-websites/youraccountbook/releases>