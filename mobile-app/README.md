# 只为你记账 · Android 移动端（mobile-app）

原生 Java + WebView + SQLite 实现的 Android 应用（无 Gradle / AndroidX 依赖，可离线工具链构建），当前版本 **2.3.0**。仅包含：**资产台账、资产流水、明细账本、统计报表、业务配置**，并在「设置」内连接 PC 端配对同步；账单导入入口位于「记一笔」先选择支出 / 收入的弹窗中，支持支付宝交易明细 CSV 与微信支付账单 XLSX 导入。

## 功能

| Tab | 说明 |
|-----|------|
| 资产台账（含资产流水） | 总资产卡片、账户卡片；点击账户卡片进入该账户的资产流水（余额变动、原因、时间），可返回账户列表；支持新增账户、调整余额 / 类型 / 备注 |
| 明细账本 | 顶部仅保留关键词搜索 +「更多筛选」抽屉（起止日期、收支账户、类型、分类，默认日期范围为当月 1 日至今天，应用 / 重置）；下拉选项统一使用底部弹出滑动面板；收支汇总；记录按日期分组卡片展示，同日明细用分割线隔开；普通点击进入编辑 / 删除，长按直接打开与编辑页布局一致的只读「明细详情」页（不能修改，可查看附件）；带附件的记录显示 `📎数量` 标记 |
| 记一笔 | 底部导航正中间按钮，点击先弹出类型选择（支出 / 收入），弹窗内同时提供「导入支付宝支付账单」与「导入微信支付账单」入口；选择类型后进入记账页面（类型由选择结果确定，页面内不再提供类型切换标签，标题显示当前类型）；页面内以「记账 / 附件」两个标签页切换，弹窗高度固定、切换标签不跳动，标签内容区内部滚动，底部按钮固定；表单字段顺序为分类 → 记账时间 → 金额 → 渠道账户 → 备注；分类输入框位于首行，点击可直接手填且不预加载历史记录，长按从底部弹出历史分类选择面板（按当前收支类型去重，选择后回填）；渠道账户选择同样使用底部弹出滑动面板；记账时间使用月视图日历 + 时 / 分 / 秒三列滚轮选择，不支持手填也不触发键盘；补记历史时间时按该时间重新计算之后的资产流水；附件标签页可为该笔明细拍照或一次选择多个图片 / PDF 等附件，单个不超过 20MB、每笔最多 20 个。点击附件可在应用内预览：图片支持多张一起切换（按钮或左右滑动），PDF 支持逐页渲染预览；待上传的图片 / PDF 也可点击预览，不支持的类型保存后调用系统应用打开；已禁用长按选中文本事件（输入框 / 文本域仍可正常编辑） |
| 统计报表 | 月报 / 年报，支出 / 收入 / 结余卡片，「收支渠道统计 / 收支分类统计」两个 Tab，4 个 SVG 环形饼图；空分类（如微信账单导入后尚未补全分类的明细）在分类统计中统一显示为「未分类」 |
| 设置 | 连接 PC 端（IP、端口、配对码、设备名）；已连接后展示地址、有效期、最近同步、待同步 / 失败 / 已同步计数，可立即同步、从 PC 初始化、断开连接；存在同步冲突时展示 PC 版本与本机版本摘要，支持逐条点击「用 PC 覆盖本机」或「用本机覆盖 PC」；业务配置（支出 / 收入分类增删与保存）；关于 |

本地数据保存在 SQLite（`accountbook.db`，数据库版本 6）。PC 与 Android 各自维护 `sync_records` 同步记录表：明细新增/修改/删除（含附件增删）记一条 `transaction` 同步记录，资产台账手动新增/调整记一条 `asset` 同步记录，两端用同一套算法派生余额变化与资产流水；两端改不同记录自动合并，同一记录两端同时修改则挂起冲突由页面手工覆盖。附件文件保存在应用私有目录 `files/attachments/`，元数据随所属明细记录同步、二进制在同步后按上传/下载清单传输；「从 PC 初始化」会清空本机明细并重建同步记录基线。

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
    │   ├── MainActivity.java                      # WebView 外壳 + JS 桥接 + 返回键处理 + 拍照/文件选择回调
    │   ├── LocalApi.java                          # 本地 SQLite、业务路由、双端同步记录表、冲突缓存、附件暂存与存储
    │   ├── AlipayBillImporter.java                # 支付宝交易明细 CSV 解析与导入
    │   ├── WechatBillImporter.java                # 微信支付账单 XLSX 解析与导入
    │   ├── LedgerRebuild.java                     # 资产流水重建
    │   ├── AttachmentFileProvider.java            # 私有附件/拍照临时文件的 ContentProvider（供相机与查看器读取）
    │   └── SyncClient.java                        # 配对、同步记录表比对、冲突处理、附件上传/下载、状态刷新
    └── assets/www/
        ├── index.html
        ├── style.css
        └── app.js
```

## 构建

```powershell
cd mobile-app
.\build-apk.ps1                 # 默认版本自动读取 pc-app/wails.json 的 productVersion（与 PC 端一致，当前 2.3.0）
.\build-apk.ps1 -Version 2.3.0  # 一般无需手动指定：升级 PC 版本后重新执行脚本即可同步
```

依赖：Android SDK `D:\Android\sdk`（`platforms/android-34`、`build-tools/34.0.0`）、JDK 17+（本机使用 `D:\software\java\java17`；脚本也兼容 `D:\newsoft\java8` + `D:\newsoft\jdk-21.0.12.1` 组合）、调试签名 `%USERPROFILE%\.android\debug.keystore`（脚本会自动生成）。脚本输出 `dist\只为你记账-<channel>-<版本>.apk`。

安装到模拟器 / 真机：

```powershell
& "D:\Android\sdk\platform-tools\adb.exe" -s emulator-5554 install -r "dist\只为你记账-debug-2.3.0.apk"
& "D:\Android\sdk\platform-tools\adb.exe" -s emulator-5554 shell am start -n com.xiaoxiao.accountbook/.MainActivity
```

> 兼容说明：资产 / 流水 / 日期 / 统计卡片间距使用相邻元素的 margin 实现（不依赖旧版 WebView 不支持的 flex gap）；前端资源带版本号查询参数，WebView 禁用缓存并在启动时清理缓存，避免真机升级 APK 后仍加载旧版 CSS / JS。
>
> 说明：`build-apk.ps1` 不使用 `aapt2 -A` 打包 assets（Windows 下会写入反斜杠路径导致 WebView 找不到文件），而是在打包阶段用 ZipArchive 以正斜杠路径写入 `assets/www/*`。

## 同步协议（与 PC 端 `/sync/*` 一致）

| 接口 | 说明 |
|------|------|
| `POST /sync/handshake` | `{device_id, device_name, pairing_code}` → 返回 `device_token`、`expires_at` 等 |
| `POST /sync/records` | Bearer；上报本机全部 `sync_records`（含 `pending`）与手工冲突选择，PC 合并后返回需应用的 PC 记录、确认列表、冲突列表、需要上传的附件清单、PC 全量附件元数据及权威资产信息与明细记录 |
| `POST /sync/conflicts/resolve` | Bearer；提交冲突处理选择（`choice=pc/android`），由 PC 返回处理后的最新同步结果 |
| `GET /sync/status` | Bearer；同步后刷新 `expires_at`，返回 PC 端 `records_revision`（同步记录/冲突版本号）与旧 `revision`，心跳据此触发同步 |
| `POST /sync/attachments/upload` | Bearer；原始二进制上传单个附件（请求头携带 `X-Attachment-UUID`、`X-Transaction-UUID`、`X-Attachment-Name`、`X-Attachment-Mime`、`X-Attachment-Created-At`） |
| `GET /sync/attachments/download?uuid=...` | Bearer；回拉 PC 端的附件二进制并保存到本地附件目录 |
| `POST /sync/upload-snapshot` | Bearer；保留「从Android端初始化」兼容能力，上传完整快照（含 `attachments` 元数据），随后逐个上传附件文件 |

双端同步规则：本地任何明细新增/修改/删除（含附件变化）覆盖写入所属明细的 `transaction` 同步记录并设置 `pending=1`；资产台账手动新增/调整覆盖写入所属资产的 `asset` 同步记录（记录 `opening_balance` 与累计 `manual_delta`）；两端记录按 `entity_type + entity_uuid` 比对，`op_uuid` 相同互为确认，仅一端 `pending` 自动同步，两端同时修改同一记录判定冲突并缓存到 `sync_conflicts`，在设置页由用户逐条选择以哪端为准；其他无冲突记录仍自动合并。PC 处理完记录后返回权威资产余额与资产账户信息，Android 根据同步后的明细数据与资产账户信息重新计算本地资产流水；附件元数据随明细记录同步、文件按清单上传/下载。前台每 3 秒心跳在 `records_revision` 变化或本机有待同步记录时触发同步，界面在收到更新通知后自动刷新当前页面。

## 版本规范

- 版本号与 PC 端保持一致：`build-apk.ps1` 默认读取 `../pc-app/wails.json` 的 `info.productVersion`，APK 文件名、`versionName`、`versionCode`（2.3.0 → 20300）以及 App 内「关于 → 版本」同步更新；升级 PC 版本后直接重新执行脚本即可。
- 开发版本：`只为你记账-debug-<版本>.apk`，开发阶段只递增最后一位数字。
- 发行版本：`只为你记账-release-<版本>.apk`，仅在明确发行指令后生成。

## 正式版打包（发行版）

- 调试包：`pwsh -File build-apk.ps1` → `dist\只为你记账-debug-<版本>.apk`（debug.keystore 签名）。测试包使用独立包名 `com.xiaoxiao.accountbook.test`、应用名「只为你记账测试」、FileProvider authority `com.xiaoxiao.accountbook.test.files`，可与正式包 `com.xiaoxiao.accountbook` 同时安装，SQLite、附件与偏好数据互相独立，不会覆盖或清除正式包数据。
- 正式版：`pwsh -File build-apk.ps1 -Channel release` → `dist\只为你记账-release-<版本>.apk`，沿用 `pc-app\wails.json` 的版本号，使用 `D:\psoftware\keystoreManager\data\youraccountbook\keystore\accountbook-release.jks` 正式签名（配置见同目录 `keystore.properties`；脚本依次查找 `ACCOUNTBOOK_KEYSTORE_PROPERTIES` 环境变量、`mobile-app\keystore.properties`、该管理器目录。后续升级包必须使用同一签名）。
- 当前正式版 2.2.1 本地产物为 `dist\只为你记账-release-2.2.1.apk`，GitHub Release 上传时重命名为 `youraccountbook-release-2.2.1.apk`。
- 只有收到明确的发行指令后才允许打正式版。

## 相关入口

- 仓库主页：<https://github.com/g-websites/youraccountbook>
- 最新正式版：<https://github.com/g-websites/youraccountbook/releases>