# 只为你记账 2.0 · PC 端（pc-app）

用 **Go + Wails v2 + SQLite** 重写的 PC 端桌面应用。功能、接口口径、数据库设计与 1.0（`D:\project2026\gAccountBook`，Python / FastAPI / pywebview，v1.5.3）**完全一致**，仅升级技术架构。

## 1. 技术栈与架构

| 层 | 实现 |
|----|------|
| 桌面外壳 | Wails v2.12（WebView2）+ energye/systray 系统托盘 |
| 前端 | 原 1.0 `index.html` / `style.css` / `app.js`（视觉与交互不变），仅替换传输层 |
| 进程内 API | `internal/api`：Go 1.22+ `ServeMux` 复刻 1.0 全部 `/api/*` 路由，不监听本地端口 |
| 业务层 | `internal/service`：交易、资产、账户备忘、计划、配置、统计、转账/还款、导出、恢复、同步、AI 记账 / AI 助手 |
| 数据层 | 纯 Go 驱动 `modernc.org/sqlite`（免 CGO / 免 gcc），单连接串行写入；表结构与 1.0 一致并由 `InitSchema` 做增量对齐与 `sync_log` 迁移 |
| Excel 导出 | `github.com/xuri/excelize/v2`，工作簿结构、样式、合计区与 1.0 一致 |

调用链：`app.js` 的 `api(method, url, body)` → Wails 绑定 `App.Api` → `api.Server.Call`（内存 ResponseWriter 调用同一套 handler）→ `service` → SQLite。错误仍以 1.0 的 `detail` 原文返回给前端 toast。

### 目录结构

```
pc-app/
├── main.go                # Wails 启动、窗口尺寸/最大化/启动隐藏、资源嵌入
├── app.go                 # Wails 绑定：Api / ExportLedger / PickDBFile / RestoreDB / QuitApp；生命周期与托盘事件
├── tray_windows.go        # 系统托盘（显示主窗口 / 设置 / 记一笔 / AI记账 / 退出）
├── winutil_windows.go     # 屏幕尺寸、消息框等 Win32 辅助
├── wails.json             # Wails 配置（无 npm 构建，直接使用 frontend 静态资源）
├── build/                 # 图标（icon.ico / appicon.png / windows/icon.ico）与产物 build/bin/只为你记账-debug-<版本>.exe
├── build.ps1              # 打包脚本（debug / release 通道命名与版本号管理）
├── frontend/
│   ├── index.html         # 1.0 页面（版本标签 v2.0.0，app.js 以 ES Module 加载）
│   ├── static/            # 1.0 CSS / JS / 图标
│   └── wailsjs/           # wails build 自动生成的绑定与 runtime
└── internal/
    ├── config/            # 数据目录解析、app_config.json、日志
    ├── database/          # 建表 SQL、结构对齐、sync_log 唯一约束迁移
    ├── models/            # 数据模型、时间格式（DB 空格微秒 / JSON ISO）
    ├── service/           # 全部业务逻辑（含 sync.go、ai_*.go、export.go、restore.go）
    └── api/               # /api/* 路由 + 进程内 Call + Go 测试
```

## 2. 运行期目录与配置

数据根目录解析顺序：环境变量 `ACCOUNTBOOK_DATA_DIR` → `wails dev`（带 `-assetdir`）时为当前工作目录 → 其余（打包后的 exe）为 **exe 所在目录**（绿色便携，可整体拷贝）。

```
<数据根>/
├── config/app_config.json     # 窗口位置尺寸、close_to_tray、start_minimized、autostart、sync_enabled、sync_port
├── logs/app.log               # 运行日志
└── data/
    ├── account.db             # SQLite 主库（与 1.0 同一个库文件，可直接互相打开）
    └── account.db.bak.YYYYmmdd_HHMMSS   # 恢复旧库前的自动备份
```

- `close_to_tray` 默认 `true`：点窗口 X 隐藏到托盘；托盘菜单可显示主窗口、进入设置、记一笔、AI 记账、退出。
- `autostart`：写 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 的 `ZhiWeiNiJiZhang` 值，无需管理员权限。
- 默认窗口为屏幕 80%，最小 `980×850`；位置尺寸与最大化状态持久化到 `app_config.json`。
- 绑定 `App.Api` 不经过网络端口；局域网同步服务仅在设置页开启「设备同步」后监听 `0.0.0.0:8765`（端口可配置），只暴露 `/sync/*`。

## 3. 与 1.0 的一致性

- **路由**：`/api/transactions`、`/api/assets`、`/api/assets/{id}/ledger`、`/api/accounts`、`/api/plans`、`/api/config`、`/api/system/config`、`/api/system/quit`、`/api/system/restore-db`、`/api/ai/parse`、`/api/ai/transfer`、`/api/transfer`、`/api/ai/repayment`、`/api/ai/messages`、`/api/ai/assistant-chat`、`/api/date-range`、`/api/stats`、`/api/export/ledger`、`/api/sync/*`，方法、参数、响应结构、错误 `detail` 文案与 1.0 一致。
- **数据库**：表、列、索引与 1.0 一致；旧库（含 1.0 现有 `account.db`）打开时自动 `AlignSchema` 补齐缺失列/表，并迁移带 `UNIQUE(event_uuid)` 的旧 `sync_log`（保留历史行）。
- **业务口径**：银行家舍入 `round2`、余额调整与流水撤销前缀、转账/还款本金不进明细（手续费进支出）、计划日期锁定与实际时间联动、统计空月份补零、导出工作簿六个 sheet 及样式、恢复旧库时保留当前库新结构等均按 1.0 逐段移植。
- **AI**：`/api/ai/parse`、`/api/ai/assistant-chat` 的提示词、工具 JSON、DSML 文本工具调用兜底解析、8 个查询工具与 5 个写工具校验、消息 `meta.tool_trace` 持久化与 1.0 一致。

### 与 1.0 的已知差异（仅实现细节，不影响功能）

1. 前端不再是 HTTP `fetch`：`api()` 改为调用 Wails 绑定；导出改用系统「另存为」对话框（`ExportLedger`），恢复改用系统「打开文件」对话框（`PickDBFile` + `RestoreDB`），去掉网页 `<input type=file>` 依赖。
2. 导出的自动筛选范围在 xlsx 内被 excelize 规范化为绝对引用 `$A$1:$F$4`（openpyxl 写作 `A1:F4`，Excel 中等价）。
3. 同步 `batch_id` 幂等缓存、移动端快照的次要附加字段等沿用 1.0 现状，无新增/删减。
4. WebView2 启动参数：1.0 的 `--disable-gpu` 对应 `WebviewGpuIsDisabled: true`；Wails v2.12 没有 `--no-sandbox` 的注入入口（当前 1.0 运行环境未依赖它）。
5. 2.0 起「概览」底部统计与「统计报表」均拆分为「收支渠道统计 / 收支分类统计」两个 Tab；`/api/stats` 在保留原有字段基础上新增 `income_channels`、`expense_channels`（按收入/支出分别汇总各渠道金额），数据库结构未变。

## 4. 开发、测试与构建

环境：Windows 10+、Go 1.24+、WebView2 Runtime（Win10/11 通常已自带）；无需 gcc、无需 Node/npm。

```powershell
# 代理（本机 proxy.golang.org 不通时）
$env:GOPROXY = "https://goproxy.cn,direct"
$env:PATH = "C:\Users\gzw\AppData\Local\Programs\Go\bin;$env:USERPROFILE\go\bin;$env:PATH"

cd D:\project2026\yourAccountBook\pc-app

go build ./...          # 编译全部包
go vet ./...            # 静态检查
go test ./...           # 运行全部测试

wails build             # 生成绑定、嵌入前端并打包（产物为 build\bin\只为你记账.exe，需重命名或改用下方脚本）

# 推荐：使用打包脚本（禁止 wails build -clean，会清空 build\bin 下的 data/config/logs）
.\build.ps1             # 开发版本：只为你记账-debug-2.0.0.exe（当前版本号构建）
.\build.ps1 -Bump       # 开发迭代：版本号末位 +1（2.0.0 -> 2.0.1），同步 wails.json 与 index.html 后构建
```

### 打包版本规范

| 通道 | 命令 | 产物命名 | 规则 |
|---|---|---|---|
| 开发版本（默认） | `.\build.ps1` / `.\build.ps1 -Bump` | `只为你记账-debug-<版本>.exe` | 开发阶段每次迭代只升级版本号最后一位数字，如 `只为你记账-debug-2.0.0.exe` → `只为你记账-debug-2.0.1.exe` |
| 发行版本 | `.\build.ps1 -Channel release`（**仅在用户明确下达“发行”指令后执行**） | `只为你记账-release-<版本>.exe` | 沿用开发验收通过的最后一个版本号（如验收通过的开发版为 2.0.18，则发行版为 `只为你记账-release-2.0.18.exe`），release 不允许 `-Bump` |

版本号唯一来源为 `wails.json` 的 `info.productVersion`，`-Bump` 时脚本会同步更新 `frontend/index.html` 的版本标签和 `app.js?v=` 缓存参数；当前版本为 **2.1.1**，已生成发行版本 `只为你记账-release-2.1.1.exe`。

测试覆盖（`internal/api/*_test.go`、`internal/service/ai_assistant_test.go`）：移植 1.0 `tests/test_api.py` 与 `tests/test_sync.py` 全部用例（资产/交易/配置/系统配置/统计/恢复/账户/计划/转账），并新增导出工作簿结构、真实端口同步联调、AI 记账与助手的 mock LLM 全链路、旧 `sync_log` 迁移测试。测试全部使用临时目录隔离，不会触碰真实 `account.db`。

### 冒烟验证提示

```powershell
# 用 1.0 库的副本隔离试运行（不会修改 1.0 原库）
$env:ACCOUNTBOOK_DATA_DIR = "$env:TEMP\zwnjz-smoke"
.\build\bin\只为你记账-debug-2.0.0.exe
```

## 5. 移动端同步说明

- 「设置 → 移动端同步」开启后，PC 在 `0.0.0.0:8765`（可配置）提供局域网同步服务，页面显示局域网地址与配对码。
- 配对码为 6 位数字，**默认隐藏中间 4 位**（如 `7****9`），点击旁边的「👁 / 🙈」小眼睛切换显示；配对码 **每 5 分钟自动刷新**（页面显示倒计时），不提供手动刷新按钮；有新设备配对成功或断开连接后会立即刷新并重新隐藏。
- 配对成功后 PC 自动识别并展示已配对设备，可查看「最近同步 · 有效期至 …（剩余 N 天 / 已过期）」；支持**新设备默认有效期**（1/3/7/15/30 天，默认 7 天）、**单设备调整有效期**（从当前时间起重新计算，1~3650 天）与**断开连接**（吊销令牌，需重新配对）。
- 设备连接过期或被断开后，同步接口返回 `401`，移动端提示重新配对。
- 管理接口：`GET /api/sync/state`、`POST /api/sync/toggle`、`PUT /api/sync/default-validity`、`PUT /api/sync/devices/{id}/validity`、`DELETE /api/sync/devices/{id}`；移动端协议：`POST /sync/handshake`、`POST /sync/push`、`GET /sync/status`、`GET /sync/snapshot`。
- 移动端实现与联调步骤见 `../mobile-app/README.md`（Android 模拟器访问宿主机用 `10.0.2.2:8765`）。

## 6. 后续

- 移动端见 `../mobile-app/README.md`（Android 原生 Java + WebView + SQLite，已实现 5 个业务页面与 PC 配对同步）。
- 1.0 源码与数据仍保留在 `D:\project2026\gAccountBook`，可用于对照与回退。
## 软件授权（离线授权）

- 设置页顶部新增「软件授权」卡片：显示软件标识 `youraccountbook（只为你记账）`、本机机器码（主板/硬盘序列号 + 软件标识按 SHA-256 计算，与「只为你管理」同一套算法）、复制按钮、授权信息（授权开始时间 / 截止时间 / 剩余时间）与授权码验证。
- 授权码由 Ed25519 公私钥签名验证，公钥与 `D:\project2026\filesystem\auth` 使用同一套；私钥只在「授权码生成工具.exe」里。
- 授权码格式：`base64(软件标识|签发时间戳|有效期时间戳|机器码|签名)`，与源项目完全一致；验证通过后保存到数据库 `app_settings.license_code`，重启仍有效。
- 「授权码生成工具.exe」同目录已添加 `softwares.json`，下拉框可直接选择「只为你记账（youraccountbook）」签发授权码。
- 接口：`GET /api/license` 读取授权状态，`POST /api/license/verify` 校验并保存授权码（请求体 `{"code":"..."}`）。
- 自助授权：软件授权卡片内提供入口提示——前往 `https://pdshow.cn` 网站，点击进入「软件工具授权」这个产品，点击「演示环境」即可打开自助授权页面；「打开 pdshow.cn」按钮用系统默认浏览器打开该网站。该提示仅在未授权或授权已过期时显示，授权验证通过后自动隐藏。
- 设置页栏目顺序：软件授权 → 移动端同步 → 桌面行为 → 数据恢复。
### 授权拦截规则

- 未授权或授权已过期时不弹授权窗口；启动后自动停留在「设置」页并提示「未授权或授权已过期，请先前往设置完成授权！」。
- 未授权时仅「计划管理」「账户管理」「设置」三个模块可自由使用；点击 概览 / 资产台账 / 资产流水 / 明细账本 / 统计报表 / AI助手 / 业务配置 等导航，或「记一笔」「AI记账」及托盘里的记一笔 / AI记账入口，均会被拦截并提示。
- 授权到期时自动关闭已打开的业务弹窗并切回设置页提示；验证通过后立即恢复所有功能，无需重启。
### 已取消最小化到托盘（2.0.26）

- 移除系统托盘功能：关闭主窗口直接退出程序，启动时不再隐藏到托盘，设置页移除「关闭按钮最小化到托盘」「启动时最小化到托盘」两个开关。