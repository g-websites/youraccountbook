# 只为你记账 · PC 端（pc-app）

用 **Go + Wails v2 + SQLite** 实现的 Windows 桌面端应用，当前版本 **2.3.0**。前端与接口口径由 1.0（Python / FastAPI / pywebview）迁移而来，业务数据结构保持一致，可继续打开旧版 `account.db`。

## 1. 技术栈与架构

| 层 | 实现 |
|----|------|
| 桌面外壳 | Wails v2.12（WebView2），无系统托盘（关闭主窗口直接退出） |
| 前端 | `frontend/index.html` + `static/css/style.css` + `static/js/app.js`（ES Module，无 npm 构建） |
| 进程内 API | `internal/api`：Go 1.22+ `ServeMux` 实现 `/api/*` 路由，Wails 绑定经内存 ResponseWriter 调用，不监听本地端口 |
| 业务层 | `internal/service`：交易、资产、账户备忘、计划、配置、统计、转账/还款、导出、恢复、同步、AI 记账 / AI 助手、离线授权 |
| 数据层 | 纯 Go 驱动 `modernc.org/sqlite`（免 CGO / 免 gcc），单连接串行写入；`InitSchema` 负责建表、增量补列与 `sync_log` 迁移 |
| Excel 导出 | `github.com/xuri/excelize/v2` |
| 离线授权 | `internal/licensing`：Ed25519 验签、机器码（主板 / 硬盘序列号 + 软件标识 SHA-256，读不到时用空字符串占位） |

调用链：`app.js` 的 `api(method, url, body)` → Wails 绑定 `App.Api` → `api.Server.Call` → `service` → SQLite。错误以 `detail` 原文返回给前端 toast。

### 目录结构

```
pc-app/
├── main.go                # Wails 启动、窗口尺寸 / 最大化、资源嵌入
├── app.go                 # Wails 绑定：Api / ExportLedger / PickDBFile / RestoreDB / ImportAlipayBill / ImportWechatBill / QuitApp / 附件选择与打开；窗口状态持久化
├── winutil_windows.go     # 屏幕尺寸、消息框等 Win32 辅助
├── wails.json             # Wails 配置与版本号唯一来源（info.productVersion）
├── build.ps1              # 打包脚本（debug / release 通道与版本号管理）
├── build/                 # 图标与构建产物 build/bin/只为你记账-<channel>-<version>.exe
├── frontend/
│   ├── index.html         # 主页面（版本标签 v2.3.0，app.js 以 ES Module 加载）
│   ├── static/            # CSS / JS / 图标
│   └── wailsjs/           # wails build 生成的绑定与 runtime
└── internal/
    ├── config/            # 数据目录解析、app_config.json、日志
    ├── database/          # 建表 SQL、结构对齐、sync_log 唯一约束迁移
    ├── models/            # 数据模型、时间格式（DB 空格微秒 / JSON ISO）
    ├── service/           # 业务逻辑（含 sync.go、ai_*.go、export.go、restore.go、license.go）
    ├── licensing/         # Ed25519 授权码与机器码
    └── api/               # /api/* 路由 + 进程内 Call + Go 测试
```

## 2. 运行期目录与配置

数据根目录解析顺序：环境变量 `ACCOUNTBOOK_DATA_DIR` → `wails dev`（带 `-assetdir`）时为当前工作目录 → 其余（打包后的 exe）为 **exe 所在目录**（绿色便携，可整体拷贝）。

```
<数据根>/
├── config/app_config.json     # 窗口位置尺寸、autostart、sync_enabled、sync_port、sync_validity_days
├── logs/app.log               # 运行日志
└── data/
    ├── account.db             # SQLite 主库（兼容 1.0 库文件）
    ├── attachments/           # 明细账本附件文件（随机文件名落盘）
    ├── archives/              # 归档账本副本 account-from-开始时间-to-结束时间.db
    └── account.db.bak.YYYYmmdd_HHMMSS   # 恢复旧库前的自动备份
```

- 关闭主窗口直接退出程序（2.0.26 起已移除系统托盘及「最小化到托盘」开关）。
- `autostart`：写 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 的 `ZhiWeiNiJiZhang` 值，无需管理员权限。
- 默认窗口为屏幕 80%，最小 `980×850`；位置尺寸与最大化状态持久化到 `app_config.json`。
- 绑定 `App.Api` 不经过网络端口；局域网同步服务仅在设置页开启「移动端同步」后监听 `0.0.0.0:8765`（端口可配置），只暴露 `/sync/*`。

## 3. 功能与页面

- 侧栏模块：**概览、账户管理、资产台账、资产流水、明细账本、统计报表、设置**（7 个）。
- 设置页栏目顺序：**软件授权 → 移动端同步 → 账本归档 → 桌面行为（开机自启）→ 数据恢复**；支付宝 / 微信账单导入入口位于「明细账本」工具栏「记一笔」左侧与左侧栏「记一笔」上方。
- 概览与统计报表均包含「收支渠道统计 / 收支分类统计」两个 Tab，`/api/stats` 返回 `categories`、`income_categories`、`channels`、`expense_channels`、`income_channels`；空分类在分类统计中统一汇总为「未分类」。
- 前端已移除 AI 记账入口按钮与计划管理 / 业务配置 / AI 助手页面入口；对应后端路由与数据表保留。
- 统计口径与业务规则：银行家舍入 `round2`；转账 / 还款本金不进明细，手续费记支出；余额调整与流水撤销前缀；统计空月份补零；导出工作簿六个 sheet（明细导出保持「日期、类型、分类、渠道、金额、备注」六列）；恢复旧库时保留当前库新结构。
- **记账时间与明细交互**：记账时间精确到时分秒，日期与时间合并为一个时间选择器；补记历史时间时按该时间重新计算之后的资产流水。明细右键菜单仅保留「详情」，打开与编辑页面相同的只读表单（标题「明细详情」，不能修改、保存、删除，附件仍可打开）；归档只读窗口中明细操作列显示文字「详情」。
- **账本归档**：在设置页先点击「立即归档」，仅通过 `VACUUM INTO` 生成 `data/archives/account-from-开始时间-to-结束时间.db` 并通过 SQLite 校验，当前账本不变；待初始化状态持久化在 `app_settings.archive_pending`。归档版本在独立只读窗口打开（新进程 `--archive-view <path>`，窗口标题标明只读），主窗口当前账本不受影响。用户确认归档版本正常后手动点击「立即初始化」并二次确认，才会清空当前明细与资产流水、保留资产余额（同步更新期初基准，不写入初始余额流水），且不可回滚；初始化后手机端可通过「从 PC 端初始化」与当前状态保持一致。相关接口：`POST /api/archive`、`POST /api/archive/initialize`、`GET /api/archive/state`。
- **明细附件**：记一笔 / 修改记录的弹窗支持一次选择多个图片、PDF 等文件作为附件（点击已上传附件可用系统默认程序打开，可移除）；单个文件上限 20MB，每笔最多 20 个附件，转账不挂附件。附件元数据存于 `transaction_attachments` 表（含 `sync_uuid` 同步标识），文件存于 `data/attachments/`；删除单条附件或删除明细时同步清理磁盘文件；删除明细、从移动端初始化快照也会清理对应附件。相关接口：`GET /api/transactions/{id}/attachments`、`POST /api/transactions/{id}/attachments`（`{"paths":[...]}`）、`DELETE /api/attachments/{id}`；Wails 绑定：`PickAttachmentFiles`、`AddTransactionAttachments`、`OpenAttachment`。附件元数据随所属明细的同步记录一起同步，二进制通过 `POST /sync/attachments/upload` 与 `GET /sync/attachments/download?uuid=...` 传输。
- **账单导入**：明细账本工具栏「记一笔」左侧与左侧栏「记一笔」上方提供「支付宝账单导入」与「微信账单导入」两个入口，导入结果通过弹窗展示。
  - **支付宝账单 CSV（GBK/GB18030、UTF-8）**：交易时间 → 日期 + 时分秒；交易分类 → 分类；收/支 → 类型；金额 → 金额；收/付款方式 → 资产账户（截取 `&` 之前部分，`账户余额` 与 `余额宝` 统一归为 `支付宝账户余额`）；交易订单号存入 `transactions.external_order_no` 唯一索引并用于去重；交易对方 + 商品说明 → 备注。`不计收支` 默认按支出导入（小荷包消费等），退款成功与余额宝收益发放按收入导入，`余额宝-自动转入` 作为同账户内部划转跳过。
  - **微信支付账单 XLSX**：自动定位表头并跳过导出说明；交易时间 → 日期 + 时分秒；收/支 → 类型；金额 → 金额；支付方式 → 资产账户（`零钱` 映射为 `微信零钱`，所有收入统一计入 `微信零钱`）；交易单号存入 `transactions.external_order_no` 唯一索引并用于去重；交易对方 + 商品 → 备注；分类留空供用户后续补全，统计分类时归入「未分类」。
  - 两种导入都会自动创建不存在的资产账户，新账户保持「待设置余额」状态（`assets.balance_pending = 1`）；用户稍后在资产台账编辑并填写当前余额时，按「当前余额 - 全部明细净变动 - 其他保留流水净变动」倒推期初基准，再重建完整资产流水，最终余额与输入值一致。资产流水不单独记录「登记资产初始余额」「手动调整余额」：创建资产、填写待设置余额、归档初始化及手动修改资产余额都只更新期初基准，手动修改余额产生的差额会让历史每条流水的前后余额同步平移。相关接口：`POST /api/import/alipay`、`POST /api/import/wechat`（均为 `{"path":"..."}`）；Wails 绑定：`ImportAlipayBill`、`ImportWechatBill`。

## 4. 离线软件授权

- 软件标识固定为 `youraccountbook（只为你记账）`。机器码输出 `XXXX-XXXX-XXXX-XXXX` 16 位：由主板序列号（占位符时退 BIOS 序列号，仍不可用则为空字符串）+ 第一个非 Removable 盘序列号（不可用则为空字符串）+ 软件标识，按 `OFY-MACHINE-V1` 域前缀做 SHA-256。序列号读不到时不再报错，以空字符串占位参与计算（这类机器会共享同一个机器码）。
- 修复：主板/BIOS、硬盘序列号读取失败或为占位符时，不再向前端返回错误，改为空字符串占位继续生成机器码；原先能正常生成机器码的电脑结果与此前完全一致（`core_test.go` 的 `TestMachineCodeLegacyGolden` 已固化旧算法基准值）。
- 授权码为 Ed25519 签名：`base64(软件标识|签发时间戳|有效期时间戳|机器码|签名)`，公钥编译进 exe（`internal/licensing/public.pem`），私钥仅在外部「授权码生成工具」中保管。
- 接口：`GET /api/license` 读取授权状态；`POST /api/license/verify` 校验并保存授权码到 `app_settings.license_code`，重启有效。
- 自助授权入口：前往 `https://pdshow.cn` →「软件工具授权」→「演示环境」；提示仅在未授权或授权过期时显示，验证通过后自动隐藏。
- **授权拦截规则**：未授权或已过期时启动后停留在「设置」页并提示「未授权或授权已过期，请先前往设置完成授权！」；仅「账户管理」「设置」可自由使用，点击 概览 / 资产台账 / 资产流水 / 明细账本 / 统计报表 或「记一笔」均被拦截并提示；授权到期时自动关闭业务弹窗并切回设置页，验证通过后立即恢复全部功能，无需重启。

## 5. 开发、测试与构建

环境：Windows 10+、Go 1.24+、wails CLI v2.12.0、WebView2 Runtime；无需 gcc、无需 Node/npm。

```powershell
# Go 与 wails CLI（仅首次）
# go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0
# 模块代理（proxy.golang.org 不通时）
$env:GOPROXY = "https://goproxy.cn,direct"
# 若 go / wails 不在 PATH，按本机安装位置补充，例如：
$env:PATH = "D:\software\Go\bin;$env:USERPROFILE\go\bin;$env:PATH"

cd pc-app

go build ./...          # 编译全部包
go vet ./...            # 静态检查
go test ./...           # 运行全部测试

wails build             # 生成绑定、嵌入前端并打包（产物 build\bin\只为你记账.exe，需重命名或改用脚本）

# 推荐：使用打包脚本（禁止 wails build -clean，会清空 build\bin 下的运行期数据）
.\build.ps1             # 开发版本：只为你记账-debug-<版本>.exe
.\build.ps1 -Bump       # 开发迭代：版本号末位 +1（2.3.0 -> 2.3.1），同步 wails.json 与 index.html 后构建
```

### 打包版本规范

| 通道 | 命令 | 产物命名 | 规则 |
|---|---|---|---|
| 开发版本（默认） | `.\build.ps1` / `.\build.ps1 -Bump` | `只为你记账-debug-<版本>.exe` | 开发阶段每次迭代只升级版本号最后一位数字 |
| 发行版本 | `.\build.ps1 -Channel release`（**仅在明确发行指令后执行**） | `只为你记账-release-<版本>.exe` | 沿用开发验收通过的最后一个版本号，release 不允许 `-Bump` |

版本号唯一来源为 `wails.json` 的 `info.productVersion`，`-Bump` 时脚本会同步更新 `frontend/index.html` 的版本标签和 `app.js?v=` 缓存参数；当前版本为 **2.2.1**，开发验证产物为 `build\bin\只为你记账-debug-2.2.1.exe`，本地发行产物为 `build\bin\只为你记账-release-2.2.1.exe`，GitHub Release 上传时重命名为 `youraccountbook-release-2.2.1.exe`。

测试覆盖（`internal/api/*_test.go`、`internal/service/*_test.go`、`internal/database/*_test.go`、`internal/licensing/core_test.go`）：交易 / 资产 / 配置 / 统计 / 恢复 / 账户 / 计划 / 转账、支付宝账单解析与导入去重、自动创建待设置余额账户及余额倒推流水、旧库字段迁移、明细附件上传与清理、导出工作簿结构、同步联调与鉴权、AI 记账与助手 mock 全链路、旧 `sync_log` 迁移、授权码与机器码校验等；测试均使用临时目录隔离，不会触碰真实 `account.db`。

### 冒烟验证提示

```powershell
# 用隔离目录试运行（不会修改真实数据）
$env:ACCOUNTBOOK_DATA_DIR = "$env:TEMP\zwnjz-smoke"
.\build\bin\只为你记账-release-2.2.1.exe
```

## 6. 移动端同步说明

- 「设置 → 移动端同步」开启后，PC 在 `0.0.0.0:8765`（可配置）提供局域网同步服务，页面显示局域网地址与配对码。
- 配对码为 6 位数字，**默认隐藏中间 4 位**（如 `7****9`），点击旁边的「👁 / 🙈」切换显示；配对码 **每 5 分钟自动刷新**（页面显示倒计时），不提供手动刷新按钮；有新设备配对成功或断开连接后会立即刷新并重新隐藏。
- 配对成功后 PC 自动识别并展示已配对设备，可查看「最近同步 · 有效期至 …（剩余 N 天 / 已过期）」；支持**新设备默认有效期**（1/3/7/15/30 天，默认 7 天）、**单设备调整有效期**（1~3650 天）与**断开连接**（吊销令牌，需重新配对）。
- 设备连接过期或被断开后，同步接口返回 `401`，移动端提示重新配对。
- 管理接口：`GET /api/sync/state`、`POST /api/sync/toggle`、`PUT /api/sync/default-validity`、`PUT /api/sync/devices/{id}/validity`、`POST /api/sync/devices/{id}/init-from-android`、`DELETE /api/sync/devices/{id}`；移动端协议：`POST /sync/handshake`、`POST /sync/push`、`GET /sync/status`、`GET /sync/snapshot`、`POST /sync/upload-snapshot`、`POST /sync/records`（双端同步记录表比对与合并）、`POST /sync/conflicts/resolve`、`POST /sync/attachments/upload`（原始二进制附件上传，按 `X-Attachment-UUID` 幂等）、`GET /sync/attachments/download?uuid=...`（下载附件二进制）；旧 `POST /sync/push`、`GET /sync/snapshot`、`POST /sync/upload-snapshot` 保留兼容。
- 双端同步记录表架构：PC 与 Android 各自维护 `sync_records`（主键 `entity_type + entity_uuid`，字段 `action / op_uuid / payload_json / pending / updated_at`）。本地发生**明细新增/修改/删除**（含附件增删）记一条 `transaction` 同步记录；**资产台账手动新增/修改/删除**记一条 `asset` 同步记录（余额调整以累计 `manual_delta` 表达，不直接覆盖对方最终余额）；PC 端转账/还款记一条 `asset_transfer` 同步记录并携带手续费明细标识。明细派生出的余额变化与资产流水不单独记同步记录，两端应用同一条记录时使用同一套算法（`round2`、收支方向、撤销冲销、流水原因一致）。
- 同步比对流程（`POST /sync/records`）：Android 上报本机全部同步记录（含 `pending` 标记）与用户手工冲突选择；PC 按优先级先应用资产/转账/明细记录并重算余额流水，再下发 PC 端新增或已修改的记录；两端 `op_uuid` 相同则互为确认并清除待同步标记；仅一端 `pending` 时自动覆盖旧基线；两端都为 `pending` 且 `op_uuid` 不同（或基线内容分叉）时判定冲突，双方保留各自版本并写入 `sync_conflicts`，不自动覆盖；处理完全部记录后 PC 返回权威 `assets / asset_ledgers / 分类` 快照，Android 据此校准余额与流水链。空账本 PC 或无记录的新设备会收到对方全部基线记录，历史数据可自动补齐。
- 冲突处理：PC 设置页与 Android 设置页均展示待处理冲突的双方版本摘要；点击「用 PC 覆盖」会将 PC 版本标记为强制下发直到 Android 确认，点击「用 Android 覆盖」则 PC 立即应用 Android 版本并清除冲突，随后 Android 同步时确认清除待同步标记。管理接口：`GET /api/sync/conflicts`、`POST /api/sync/conflicts/resolve`。
- 附件同步：明细记录 payload 携带附件元数据（`attachment_uuid / file_name / mime_type / size / created_at`），PC 处理 Android 记录后会返回需要上传的附件清单，Android 再调用 `/sync/attachments/upload` 上传二进制；PC 返回全部附件元数据，Android 对本地缺失文件调用 `/sync/attachments/download` 回拉。删除附件通过刷新所属明细的同步记录体现。
- 移动端实现与联调步骤见 [`../mobile-app/README.md`](../mobile-app/README.md)（Android 模拟器访问宿主机用 `10.0.2.2:8765`）。

## 7. 相关入口

- 仓库主页：<https://github.com/g-websites/youraccountbook>
- 最新正式版：<https://github.com/g-websites/youraccountbook/releases>