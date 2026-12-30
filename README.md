# 只为你记账（youraccountbook）

个人记账软件，包含 **Windows 桌面端**（Go + Wails v2 + SQLite）与 **Android 移动端**（原生 Java + WebView + SQLite），两端支持局域网配对同步。当前开发版本：**2.3.0**（最新正式版 2.2.1）。

## 功能特性

- **明细账本**：支出 / 收入 / 转账登记，支持按收支账户、类型、分类、日期范围和关键字筛选（默认日期范围为当月 1 日至今天），记录编辑与删除；记账时间精确到时分秒，日期与时间合并为一个时间选择器，补记后按记账时间重新计算之后的资产流水；支持为每笔明细上传多个附件（图片、PDF 等收据 / 发票），Android 端同时支持拍照添加，PC 与 Android 均支持附件预览与多图切换；PC 端明细右键「详情」进入只读详情，Android 端普通点击编辑、长按直接进入只读详情；Android 端记一笔分类位于首行，点击手动输入且不预加载历史记录，长按从底部弹出历史分类选择面板；记账时间使用月视图日历与时分秒滚轮选择；Android 端附件会随同步接口一并上传到 PC 端保存。
- **资产台账与流水**：资产账户余额管理，余额支持暂不设置；余额一旦设置会记录设置时间作为余额锚点，只有该时间之后记账的明细才影响账户余额变动，之前补记的明细不改变当前余额；再次修改余额会以新的当前时间重新建立锚点。资产流水不再单独建表维护，而是直接查询明细账本生成，列表只展示交易时间、带符号的变动金额（收入 `+`、支出 `-`）与变动原因（读取明细备注）；支持账户间转账与信用卡 / 花呗等负债还款（本金不进入明细，折入余额基准以保留余额影响，手续费记支出并出现在流水中）；支付宝 / 微信账单导入自动创建的账户保持「待设置余额」状态，导入的历史明细不会改变当前余额，用户填写当前余额后以填写时刻为锚点。
- **账本归档（PC 端）**：在两端完全同步一致后，PC 端可将当前账本归档为 `account-from-开始时间-to-结束时间.db` 副本；归档后先在独立只读窗口验证归档版本，确认无误后手动点击「立即初始化」才会清空当前明细与流水、保留资产余额（仅保留期初基准，不写入初始余额流水）；需要时可再次打开归档账本只读查看，手机端通过「从 PC 端初始化」与 PC 当前状态保持一致。
- **账户管理**：平台账号、网址、密码、备注登记。
- **统计报表**：月报 / 年报，支出、收入、结余汇总；「收支渠道统计 / 收支分类统计」两个 Tab 与环形图；空分类（如微信账单导入后尚未补全分类的明细）在分类统计中统一显示为「未分类」。
- **数据与导出**：数据本地 SQLite 存储；明细导出 Excel 工作簿（六个工作表）；支持从 `.db` 备份恢复（恢复前自动备份当前库）；PC 端在明细账本工具栏「记一笔」左侧及左侧栏「记一笔」上方提供支付宝 / 微信账单导入入口，Android 端在「记一笔」先选收支的弹窗中提供同样大小的导入按钮；支持支付宝交易明细 CSV 与微信支付账单 XLSX 导入，交易单号 / 交易订单号唯一去重，自动创建待设置余额账户；支付宝按收/付款方式映射资产账户，微信按支付方式映射（`零钱` 记为 `微信零钱`，所有收入统一计入 `微信零钱`），微信分类留空供后续补全。
- **AI 记账 / AI 助手**：兼容 OpenAI 接口的 AI 记账解析与工具调用（后端接口与配置保留）。
- **离线软件授权**：Ed25519 授权码 + 本机机器码校验，支持有效期与永久授权；未授权时仅「账户管理」「设置」可用。
- **移动端同步**：PC 端开启同步后在局域网 `8765` 端口提供同步服务，6 位配对码每 5 分钟自动刷新，支持设备有效期管理与断开连接；PC 与 Android **各自维护 `sync_records` 同步记录表**——明细新增/修改/删除各记一条同步记录，资产台账手动新增/编辑/删除各记一条同步记录，两端使用同一套算法派生资产余额与资产流水（资产流水由明细账本实时查询，不参与同步）；两端修改不同记录时自动双向合并，只有两端同时修改同一条记录（`entity_type + entity_uuid`）才判定为冲突，不自动覆盖，并在 PC 与 Android 设置页列出冲突摘要，由用户逐条选择「用 PC 覆盖」或「用 Android 覆盖」；附件元数据随明细记录同步、二进制通过同步附件接口上传/下载，转账/还款也通过源操作同步，保证两端余额与流水一致。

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