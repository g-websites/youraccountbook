# 只为你记账（youraccountbook）

个人记账软件，包含 **Windows 桌面端**（Go + Wails v2 + SQLite）与 **Android 移动端**（原生 Java + WebView + SQLite），支持支付宝 / 微信账单导入和局域网配对同步。当前开发版本：**2.3.0**（最新正式版 2.2.1）。

## 支付宝 / 微信账单导入

PC 端与 Android 端均支持账单导入：

- **支付宝账单**：选择支付宝导出的交易明细 CSV，自动识别交易时间、收支、金额、分类、交易对方与商品，并按收/付款方式匹配资产账户。
- **微信支付账单**：选择微信导出的支付账单 XLSX，自动导入交易时间、收支、金额、交易单号、交易对方与商品；`零钱` 记为 `微信零钱`，所有收入统一计入 `微信零钱`。
- 微信账单分类先留空，用户可后续补全；统计报表中空分类统一显示为「未分类」。
- 导入按交易单号 / 交易订单号自动去重，缺失的资产账户会自动创建；新账户余额保持待设置状态，后续填写当前余额即可。

## 功能特性

- **明细账本**：登记支出、收入和转账，支持编辑、删除与多附件；记账时间精确到秒，补记历史记录会自动重算之后的资产流水。
- **明细筛选**：PC 与 Android 均支持按日期范围、收支账户、类型、分类和关键字筛选，默认显示当月 1 日至今天。
- **资产台账与流水**：管理资产账户和余额，余额可以暂不设置；资产流水直接按明细记录展示，支持账户转账和信用卡 / 花呗还款。
- **账本归档（PC 端）**：两端完全同步后可将账本归档为独立只读数据库；确认归档正常后手动初始化当前账本，归档版本可随时只读查看。
- **统计报表**：提供月报、年报及收支渠道 / 分类统计；没有分类的明细统一归入「未分类」。
- **账户管理**：登记平台账号、网址、密码和备注。
- **数据与导出**：数据保存在本地 SQLite，支持明细导出 Excel，以及数据库备份和恢复。
- **AI 记账 / AI 助手**：保留兼容 OpenAI 接口的解析与助手能力。
- **离线软件授权**：通过机器码和 Ed25519 授权码离线校验，未授权时仅账户管理和设置可用。
- **移动端同步**：Android 通过局域网与 PC 配对同步明细、资产账户和附件；同一记录两端同时修改时不会自动覆盖，由用户手动选择以哪端为准。

## 仓库结构

```
youraccountbook/
├── pc-app/          # Windows 桌面端（Go + Wails v2 + SQLite）
│   ├── frontend/    # 页面静态资源（index.html / css / js）
│   ├── internal/    # config / database / models / service / api / licensing
│   ├── build.ps1    # PC 端打包脚本（debug / release）
│   └── wails.json   # 版本号唯一来源 info.productVersion
├── mobile-app/      # Android 移动端（Java + WebView + SQLite）
│   ├── app/src/main/java/com/xiaoxiao/accountbook/
│   ├── app/src/main/assets/www/
│   └── build-apk.ps1
├── assets/          # 公共素材
└── README.md
```

## 下载（GitHub Releases）

最新正式版：<https://github.com/g-websites/youraccountbook/releases>

| 端 | 文件 | 说明 |
|---|---|---|
| Windows | `youraccountbook-release-2.2.1.exe` | 绿色便携，数据在 exe 同级 `config/`、`logs/`、`data/` |
| Android | `youraccountbook-release-2.2.1.apk` | 正式证书签名，支持覆盖升级；Android 8.0+（API 26+） |

PC 端需要 Windows 10+ 与 WebView2 Runtime（Win10/11 通常已自带）。

## 构建

### PC 端

依赖：Go 1.24+、wails CLI v2.12.0、WebView2 Runtime；无需 gcc、Node/npm。

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0

cd pc-app
go build ./...          # 编译
go test ./...           # 测试
.\build.ps1             # 开发版：只为你记账-debug-<版本>.exe
.\build.ps1 -Bump       # 版本号末位 +1 后构建
.\build.ps1 -Channel release   # 正式版：只为你记账-release-<版本>.exe（需明确发行指令）
```

产物位于 `pc-app/build/bin/`。

### Android 端

依赖：Android SDK（`platforms/android-34`、`build-tools/34.0.0`，默认 `D:\Android\sdk`）、JDK 17+（或 JDK 8 编译 + JDK 21 打包）。无需 Gradle。

```powershell
cd mobile-app
pwsh -File .\build-apk.ps1                 # 调试包：dist\只为你记账-debug-<版本>.apk（独立包名，可与正式包共存）
pwsh -File .\build-apk.ps1 -Channel release  # 正式包：dist\只为你记账-release-<版本>.apk
```

正式包签名配置按顺序查找：环境变量 `ACCOUNTBOOK_KEYSTORE_PROPERTIES` → `mobile-app\keystore.properties` → `D:\psoftware\keystoreManager\data\youraccountbook\keystore.properties`，后续版本必须使用同一证书。

### 版本与发布规范

- 版本号唯一来源为 `pc-app/wails.json` 的 `info.productVersion`，Android 端默认读取同一版本号。
- 开发迭代仅递增末位数字（如 `2.3.0` → `2.3.1`）；正式版仅在明确发行指令后构建。
- GitHub Release 上传时将产物重命名为 `youraccountbook-release-<版本>.exe` 与 `youraccountbook-release-<版本>.apk`。

## 文档

- PC 端说明：[pc-app/README.md](pc-app/README.md)
- Android 端说明：[mobile-app/README.md](mobile-app/README.md)