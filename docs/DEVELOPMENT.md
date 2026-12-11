# Desktop 开发与构建指南

AI 助手已内置（需要联网，见[快速开始](QUICK_START.md#ai-助手)），实现细节见 [AI 助手与本地桥接](AI.md)。

Gemsnote Desktop 使用 Go + Wails v2.12.0 构建，前端是主仓库 Vue Web UI 的构建产物，嵌入桌面应用二进制。客户端通过本地 bridge 提供离线 API，并将需要服务端处理的请求代理到 Gemsnote API2。

## 正文下载与时间语义

增量同步发现笔记 USN 变化后先获取正文，再将正文、元数据、服务端时间和 USN
一次写入 SQLite；下载失败不会提前确认笔记版本。下载期间本地出现修改则停止覆盖、
保留 dirty 数据并报错。完全同步检查全部元数据，但只下载 USN 不同或缺失的正文；
需要重建正文缓存时使用重新同步。清空正文也是有效更新。

`getSyncNotes` 和 `getNote` 的服务端元数据 DTO 也会序列化 `Content:""` 占位字段，
不能依据字段存在就认为已下载正文。API 客户端在这两个入口清除 `ContentPresent`，
只有 `getNoteContents` 等真实正文响应可以保留该标志（包括有效的空正文）。
回归测试必须经过真实形状的 HTTP JSON 解码、同步和 SQLite 落库路径。

SQLite schema v3 新增 `local_edited_time`（bridge 字段 `LocalEditedTime`），记录本机
编辑时间，上传不发送此字段，也不发送 `UpdatedTime`；后者由服务端生成并回写本地。
已有笔记离线编辑不再覆盖上次确认的 `UpdatedTime`。全新未上传笔记的旧展示字段
暂保留创建时的本机时间，首次上传后被服务端时间替换；不要用它进行冲突裁决。
待上传笔记的数据库排序使用本机编辑时间。创建时间继续保留原始值，不因同步重置。
旧库升级只为 dirty 笔记保留其原有时间作为本机编辑时间，不能反推已经丢失的历史来源。

时间均按时间戳保存；不做客户端/服务端时差加减，不用时间决定版本胜负。同步和冲突
仍基于 USN。修改服务端时间不会触发旧 `/api` 合同变化：新客户端通过省略可选的
`UpdatedTime` 请求服务端赋值。需要修复旧版已错误确认 USN 的正文缓存时，执行重新同步。

## 目录与依赖

Desktop 是独立仓库，不包含在服务端源码或 Release 包内，也不是服务端的 Git
submodule。在服务端源码根目录执行以下命令取得客户端源码（目标目录不存在时）：

```bash
git clone https://github.com/gemsnote/gemsnote-desktop.git desktop-app
```

已有检出时不要覆盖目录；选择与服务端共享前端匹配的代码版本。服务端 `.gitignore`
忽略嵌套的 `desktop-app/`，两个仓库分别维护提交。

开发目录建议保持如下布局：

```text
gemsnote/
├── frontend/
├── public/tinymce/
└── desktop-app/
```

Desktop 依赖主仓库的 `frontend` 和 `public/tinymce`。需要 Go 1.23+、Node.js 22、npm、Wails CLI v2.12.0；Linux 还需要 GTK/WebKit 开发库。

安装 Wails CLI：

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0
```

Linux 常用依赖：

```bash
sudo apt-get install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
```

## 本地开发

桌面界面复用服务端仓库的共享 Vue 组件和设计令牌，桌面端特有行为见下文。本地笔记本移动 bridge 接收本地
笔记本 ID，标记 dirty，上传时转换为服务端 ID；不要把本地 ID 直接发送给服务端接口。

在 `desktop-app` 目录执行：

```bash
bash build-frontend.sh
go test ./...
wails dev
```

`build-frontend.sh` 会构建主仓库 Vue 前端，并复制到 `desktop-app/frontend/dist`。`wails dev` 和正式构建都会通过 `wails.json` 的前端钩子准备资源；如果直接运行 `go test ./...`，也必须确保 `frontend/dist` 已存在，因为 `main.go` 使用了 Go `embed`。

仅编译基础应用可在本目录执行 `wails build`，输出通常位于 `build/bin/`，应用图标来自
`build/appicon.png`。正式 AppImage、DMG、NSIS 安装包使用本仓库发布脚本，见
[Release 构建说明](RELEASE.md)，不要使用服务端的 `scripts/build-release.sh`。

## 架构约定

- 历史查询由 `webapi/local.go` 的 `listHistories` 优先调用远程历史接口，失败时读取 SQLite 中的本地编辑历史；远程查询结果不在此流程落库，不应把本地历史当作服务端完整镜像。共享笔记历史查询当前返回不支持。
- 新的服务端请求统一使用 `/api2`，编码遵循各端点合同，不得重新引入旧 `/api`。JSON、表单和 multipart 不能互换；当前同步笔记写入仍使用表单，详见[服务端 API2](https://github.com/gemsnote/gemsnote/blob/main/docs/development/API2_OPENAPI.yaml)。
- 本地 bridge 负责 SQLite 中的笔记、笔记本、标签、附件和同步队列，保证离线使用。
- 服务端专属功能通过 API2 代理；登录必须在线验证，注销清除本地登录状态但保留缓存。
- 同步使用服务端 ID，不能把本地 SQLite 自增键当作服务端资源 ID。
- 本地 SQLite 数据库位于平台默认 Gemsnote 数据目录；`db/migrations.sql` 提供基础结构，`db/db.go` 按 `PRAGMA user_version` 执行 v2/v3 等增量迁移。修改结构时需同时检查两者及升级测试。

“关于”通过本地 `GET /api2/desktop/about` 获取当前客户端的版本、平台、架构和 Go 运行时，不依赖远程服务端或 `window.go` 绑定。该端点只属于 desktop bridge。

登录后按用户 ID 检查实际 SQLite 缓存（含部分下载和共享内容），不能把读取失败、用户名或保存的服务器地址变化当作“没有缓存”。已有缓存时保持自动同步暂停，由用户选择“暂不同步”或确认“重新同步”；无缓存时可调用本地 `POST /api2/web/resetSync` 并传入 `initial=true`，后端仍须在同步锁内重新检查缓存为空，否则返回 `confirmationRequired`。只有用户明确确认的重置请求才传 `confirm=true`。

同步进度同时通过 Wails `sync-progress` 事件和本地 `GET /api2/web/syncProgress` 提供。前端在进度窗打开时每 500ms 查询一次本地快照，不请求远程服务端；请求完成后停止。字段 `RunID` 为本次任务标识；`Running`、`Mode`、`Stage` 表示状态，`Current`/`Total` 表示当前阶段完成数量（`Total=0` 表示未知总量），`Percent` 是粗粒度流程进度。未知总量时显示等待动画与已完成数量，不伪造精确百分比。确认窗、进度窗和最终成功/失败以发起同步的 HTTP 请求结果为准。

完全同步和重新同步均支持本地 `POST /api2/web/cancelSync`，传入进度中的 `runId`。取消会中止该任务的 HTTP 请求和重试，等待写入结束再返回；过期任务编号不会取消下一次同步。原同步请求返回 `Ok=true, Cancelled=true`，不显示成功或失败提示。取消后暂停自动同步，保留已落库的数据和未上传修改，直到用户再次手动同步。重新同步已经清理的缓存不会因取消恢复。退出、切换账号和关闭应用前，停止并等待个人同步、共享同步和后台下载；切换完成后为新账号恢复任务入口。个人同步使用独立 API 客户端，完全同步的头像刷新在后台使用当次账号的固定凭据。

同步通过 `getSyncNotes` 每页读取最多 500 条元数据，按元数据页末条 USN 继续翻页；通过 `getNoteContents` 按 ID 每批下载最多 20 篇正文，回收站与已删除笔记只同步标题等元数据，不请求正文；正文请求保留独立的 5 分钟超时。增量与完全同步跳过 USN 相同且已缓存的正文，重新同步下载全部正常笔记正文。超过 8 MiB 或传输超时的批次自动拆小，正文落库前不确认对应 USN。

重新同步在笔记本、正文和标签落库后返回成功并关闭进度窗；图片、附件使用去重后的后台队列，最多 4 路并行下载，SQLite 落库串行进行，头像也在后台刷新。后台任务持有启动时的账号和服务器凭据，不使用前台可变的 API 客户端。注销、切换账号、再次重置和退出应用时取消并等待后台写入停止，避免旧任务污染新缓存。下载状态由本地 `GET /api2/web/downloadStatus` 返回，不能计入笔记的 dirty/未同步状态；失败仅记录后台日志，不能阻塞已完成的笔记同步。当前后台队列在进程内运行，关闭应用会取消未完成下载。

排查慢同步时查看 `API GET ... elapsed/bytes`、`Note sync page ... download/local` 和 `Background media downloads ...` 日志，以区分正文网络耗时、SQLite 写入耗时及图片附件下载；日志不输出认证 token 或笔记正文。

共享前端的文件选择按钮、确认/输入对话框和表单校验提示使用应用内语言。请复用 `FilePicker.vue` 和 `dialogs.ts`，不要直接使用原生 `alert/confirm/prompt`。系统文件选择窗口中的目录名称、系统按钮等由操作系统负责本地化；Wails v2 没有跨平台的运行时语言切换选项，应用语言不能覆盖这些系统界面。

笔记列表复用服务端仓库 `frontend/` 的排序菜单，支持创建时间、修改时间和标题各自的升序/降序。创建时间使用 bridge 返回的 `CreatedTime`，与 `UpdatedTime` 分开；相同排序值按笔记 ID 稳定排序。此菜单更新后需重新构建共享前端（`bash build-frontend.sh`）或 desktop release 才能生效，不能只更新 Go 二进制。

在服务端仓库运行 `npm --prefix frontend run test:note-sort`，可验证 Web/desktop 模式、中英文菜单、六种排序及带时区的创建时间；desktop 的 `go test ./webapi` 验证本地列表接口保留原始创建/修改时间。

## 测试

```bash
go test ./...
```

前端测试和构建在主仓库 `frontend` 目录执行：

```bash
npm ci
npm test -- --run
npm run build
npm run test:auth-sync
npm run test:desktop-ui
```

涉及同步、API2 或本地 bridge 的改动，应同时运行对应的 `sync`、`webapi`、`sharedsync` 测试，并检查离线启动、登录、完全同步、增量同步、头像和附件。

## 本地构建 Release

Wails GUI 构建依赖宿主系统原生工具链，不能用 `GOOS`/`GOARCH` 在其他系统交叉构建。Linux/macOS 使用：

```bash
scripts/build-release.sh
```

Windows PowerShell 使用：

```powershell
.\scripts\build-release.ps1
```

脚本直接读取 `api/VERSION`，无需传入版本号，并检查版本格式、依赖、前端资源和测试，然后生成对应平台安装包；客户端所需的 API2 协议版本独立读取 `api/API_VERSION`。Bash 和 PowerShell 发布脚本均在 Go 测试前调用 `build-frontend.sh`，自动准备最新的嵌入资源，干净检出无需手动预构建。完整的平台、图标、AppImage runtime、NSIS 和无 `v` 标签发布说明见 [Release 构建说明](RELEASE.md)。

安装包的显示名称按系统语言本地化：中文系统显示“珠玑笔记”，其它语言显示 “Gemsnote”；可执行文件名、数据目录名和内部包标识始终保持 `gemsnote`，避免升级和数据迁移受到影响。

## 提交前检查

提交前至少确认：

1. `go test ./...` 通过；
2. 前端测试和生产构建通过；
3. 新请求没有引用旧 `/api`；
4. 没有把 SQLite 数据库、用户缓存、构建产物或密钥加入 Git；
5. API、同步协议和本地数据库迁移与服务端兼容。

## macOS 原生菜单语言

Wails 2.12 的 App/Edit/Window 角色菜单使用硬编码英文，不会随 SPA 的语言设置自动翻译。
`internal/nativemenu` 在 `OnDomReady` 后将翻译任务投递到 AppKit 主线程，读取
`NSLocale.preferredLanguages` 的第一项：中文（`zh`，含简繁体及地区变体）使用简体中文菜单，
其它语言或缺省使用英文。遵循 macOS 为当前进程提供的语言偏好（包括系统的应用专属语言设置），
修改系统语言后需退出并重新启动；网页界面的 `SetLanguage` 不覆盖此原生菜单策略。

翻译通过原生 selector 匹配“隐藏/退出/撤销/拷贝”等项目，并递归处理编辑、窗口和语音菜单，
只替换标题，保留 Wails/AppKit 的 target、action、启用状态和快捷键。
不重建菜单、不执行 JavaScript 编辑命令，不改动依赖中的 Wails 源码。
Linux/Windows 使用空实现。macOS 的 Go 测试会编译原生菜单 fixture，验证语言优先级、
重复调用及动作/快捷键保持；可用 `go test ./internal/nativemenu` 单独运行。

## 历史正文和附件恢复

本地数据库 v4 为 `note_histories` 增加可空的 `is_markdown`、`attachments_json`，旧历史保留未知状态。新历史保存格式和附件记录，删除附件保留磁盘原件。本地恢复先验证原件与归属，然后在 SQLite 事务中保存恢复前版本、更新正文和格式、替换附件集合；附件重新标为待上传。缺失原件或旧清单未知时拒绝完整恢复。

共用 Web 界面区分“恢复正文和附件”和正文恢复。服务端历史由 `/api2/note/restoreHistory` 按稳定 ID 与 USN 恢复，要求本地无待同步修改，成功后正常同步。服务端必须同步部署本次历史保留功能；旧服务器不支持该操作时不会回退为假成功。

本地历史文件不随附件删除立即释放；手动清理文件或重置缓存可能导致历史原件缺失，此时保留当前笔记并提示失败。服务端资源保留与已删除旧文件的限制见主仓库 `docs/development/HISTORY_RESTORE.md`。


服务端账号的本地历史只代表客户端当时已缓存的附件，不能推断未下载的服务端附件不存在，因此这类本地快照保留格式与附件元数据，但不声明完整文件集合。完整恢复使用在线服务端版本；纯本地笔记或尚未同步的新笔记可使用本地完整恢复。desktop v4 另保存 `files_complete` 标记，旧行默认未知。

本轮同时修复 desktop 上传时保留已同步附件、空正文附件上传、编辑器格式上传，以及增量同步对完整附件清单的刷新（含空集合）。下载失败不覆盖本地附件集合，错误文本不能当作附件保存。

### 共享导航和接收者归属

共享导航的 `Owners` 缓存共享者公开的用户 ID 和用户名，供离线笔记信息栏显示“共享自”。
同步后即可使用，不需要缓存邮箱等完整用户资料，缓存随服务器地址和用户 ID 隔离。

`Sharing.Suggestions` 原样保留按账号隔离的历史接收者提示，不能因本地尚未缓存对应个人笔记而过滤；提示不携带邮箱。共享 Vue 输入同时接受用户名和邮箱，仍使用原 `emails` 表单字段。

API2 共享快照创建响应的 `Sharing` 保存到按服务器地址和用户 ID 隔离的 SQLite 配置缓存。`webapi/shared_navigation.go` 在 bootstrap 中转换个人笔记和笔记本的服务端 ID 为本地 ID，并且只展示当前已发布共享缓存中未撤销的原文。归类共享不进入个人 dirty/push 队列，数量在共享前端中合并展示。

本地 `POST /api2/shared/move` 接收前端 ID，校验本地可见原文和个人目标笔记本，再用目标的服务端 ID 向服务端发送 JSON；成功后更新归属缓存。复制也使用目标的服务端 ID。未同步的目标笔记本须先同步，联网失败不会伪装成移动成功。重新同步清除该账号的共享导航缓存。

测试：`go test ./webapi ./sharedsync ./db ./api`；共享前端构建后，在服务端仓库执行 `node frontend/tests/shared-notes.mjs` 验证 Web/desktop 中英文共享导航、只读按钮、移动计数、复制、RT/MD 标记，以及用户名/邮箱共享、历史接收者的键盘/点击选择。


## Hugo Markdown 导入

共享 Vue 前端统一解析单文件和 ZIP 内的 Hugo YAML、TOML、JSON front matter，读取标题、
`date`、`lastmod`、`tags`，从正文移除整个元数据块。普通 MD 使用文件名、当前时间和空标签；
有元数据时不使用文件名代替缺失标题，只提供一个日期时用于两项时间，两项均缺失或日期无效则报错。
ZIP 根目录文件导入所选笔记本，目录成为子笔记本，不创建 ZIP 文件名对应的外层目录。
本地 bridge 保存导入时间，SQLite 的 `note_import_times` 保留待上传的原始时间，
创建远端笔记时传递 `CreatedTime`、`UpdatedTime`；普通后续编辑继续使用服务端更新时间。
删除笔记本时将笔记本本身放入回收站，保留 ID 和层级。可选同时将子笔记本及全部笔记放入回收站，默认不勾选；未勾选时非空笔记本会被拒绝。
离线删除保存待同步状态，先上传待处理正文，再整本回收；同步响应的 `IsTrash` 与永久删除的 `IsDeleted` 分开处理。回收站使用 `TrashNotebooks` 在左侧笔记本栏展示可展开的子笔记本树，笔记列表只显示所选项中的笔记。各级笔记本的三点菜单可整本恢复或确认后永久删除；清空回收站使用图标按钮并要求确认。Desktop 与 Web 复用此 Vue 实现，构建时通过 `build-frontend.sh` 更新嵌入资源。运行 `bash scripts/test-notebook-trash.sh` 可构建并用 Chromium 验证桌面模式的树形展开、笔记列表、恢复与删除确认。

## Markdown Mermaid 预览

Desktop 复用服务端仓库的 Vue `NotePreview` / `MermaidDiagram` 组件。
`bash build-frontend.sh` 自动构建并复制 `frontend/dist/assets/mermaid/`，Wails 将离线渲染包嵌入程序。
无需通过 API2 获取图表，离线打开本地 Markdown 笔记即可显示 `mermaid` 代码块。
点击图表可放大，展开“图表源码”可选择复制；编辑与同步始终使用原始 Markdown。
语法错误或超出渲染限制时保留源码和局部提示。

渲染 iframe 不开放同源权限，不连接本地 bridge；图表与账号数据隔离。
依赖版本、限制和实现见[共用预览说明](https://github.com/gemsnote/gemsnote/blob/main/docs/development/MERMAID.md)。
构建后在服务端仓库运行 `node frontend/tests/mermaid.mjs`，覆盖 Web 和 Desktop 界面模式。
发布前仍须在目标平台 Wails WebView 验证；Chromium 通过不代表所有 WebKit 系统版本通过。

笔记列表由 SQLite 按账号、笔记本及过滤条件分页查询，只读取列表元数据；不得为每页重复读取全部正文。共享前端首次请求 20 条，滚动接近底部时每次追加 20 条；bridge 接受 `pageSize`（1–100，默认 100）与 `isAsc`，在 SQLite 内完成排序后分页。长列表使用虚拟渲染，Shift 多选基于已加载条目；追加不重置滚动，切换笔记本、过滤条件或排序时重新加载第一页。同级笔记本拖放通过本地 bridge 事务保存 Seq 并标记待同步，不改变父级。

回收站仅同步笔记本结构、标题及必要定位元数据。`IsTrash` 笔记不参与正文批次和媒体下载；成功上传后清理本地正文、历史及独占媒体缓存，保留 dirty 工作和正常笔记仍引用的媒体。单篇恢复在服务端通过 `/api2/trash/restoreNote` 执行，随后重新下载原文，不从空缓存上传正文。
