# AI 助手（开发中）

AI Agent 在 Gemsnote 服务端运行。Desktop 通过 API2 使用功能，不保存模型密钥；离线不可用。服务端须启用 AI 并运行独立 AI worker，配置见[服务端 AI 文档](https://github.com/gemsnote/gemsnote/blob/main/docs/development/AI.md)。

## 正文片段

助手中的“选择正文片段”会先完成保存和必要上传，再按服务端版本显示原始正文。选择最多 8000 个字符后，全文开关关闭并锁定，模型只能读取该片段；更换选区或移除选区会在下次发送时创建新会话，不继承更宽范围的历史。

默认只作参考；Markdown 可另选“允许提出替换此片段的提案”，服务端保留选区外正文，生成完整候选供确认。富文本以 HTML 源文本选择，只作参考。选区固定 USN、正文摘要和 Unicode 码点位置；来源变化会拒绝任务或批准，需要重新选择。批准后仍按既有同步流程刷新，不覆盖本地新修改。相关 browser/bridge 回归通过，完整原生应用真实服务端验收仍待完成。

## 本地桥接

- 本地 bootstrap 只声明 ProbeSupported，不因显示登录页或工作区而访问远端 AI；打开助手或账户中的 AI 配置入口时才查询能力。
- `/api2/ai/*` 仅转发白名单中的路径与 HTTP 方法，JSON 不转为表单，Bearer 来自发起时的活动账号。
- 每个请求捕获账户、服务端地址及 token；切换或注销后取消旧请求、丢弃迟到结果。取消任务使用原账户凭据，不读取可变登录代理。
- `/api2/desktop/ai/prepare` 接受本地 noteId，执行增量同步，检查 dirty 及服务端 ID 映射，返回服务端 noteId、localNoteId 和 USN。已在运行的同步不能冒充准备完成。
- 会话查询将本地 noteId 转为服务端 ID；提案中的 ID 保持服务端含义，不作为 SQLite 主键使用。
- 批准前 bridge 再检查本地笔记归属、dirty、正文、标题、标签和 USN，拒绝覆盖未上传修改。
- `/api2/desktop/ai/refresh` 批准后通过正常同步下载结果，按 resultNoteId 查找本地记录并要求其 USN 达到 resultUsn；复制结果不能与当前来源笔记比较。出现新 dirty 修改时保留数据并提示继续同步。

共享前端还检查编辑器未保存的修改。准备和批准期间暂时禁止输入；若同步带来不同内容，先更新展示并要求重新发起。服务端保存成功但本地刷新失败时分别提示，不重复执行 AI 写入。

共享前端的助手/配置视图固定原始浏览器凭据并在关闭时终止等待；账号变化后丢弃迟到结果，清理取消不借用新账号凭据。无浏览器 token 的本地 bridge 场景也会忽略已取消请求迟到的 NOTLOGIN，避免误退新会话；Go bridge 继续负责真实服务端账号、地址和 token 的绑定。

注销/切换账号会尽力取消本客户端跟踪的活动任务；失败不阻止本地注销。已提交操作不会被取消撤销。

## 其他笔记本授权

默认仅当前本人笔记。在助手中展开“其他笔记本授权范围”，可选择本人笔记本及逐篇共享参考笔记，合计最多 10 项；不自动包含子笔记本或兄弟笔记。共享列表展示标题和原作者，选择后也仅允许只读参考。默认仅允许标题/标签搜索和元数据读取，正文需另外勾选。变更范围创建新会话，不混入旧会话历史。

选项由 `/api2/ai/notebooks` 与 `/api2/ai/shared-notes` 分页读取，返回的是服务端 ID，不使用本地 ID 充当远程 ID。共享授权不会读取离线缓存来代替权限检查，也不会扩大复制/移动来源范围。跨笔记只读取服务端已经保存的内容，尚未上传的本地内容不会出现。服务端限制读取数量和分段正文，并重新验证引用权限；共享撤销、原作者禁用、被引用笔记删除或移出授权范围后，旧会话不可恢复或批准，可清空后重新选择范围。已经发给模型或下载到本机的内容不能追回。

复制/移动须另行勾选“允许提出复制或移动提案”，不由正文权限隐含开启。确认卡片展示来源、目标、附件大小及操作前后读者；复制创建独立副本，移动保留直接共享并应用目标笔记本共享。批准前 bridge 检查实际来源笔记及双侧笔记本的 dirty、ID 映射和版本，拒绝与本地保存并发执行；服务端重新校验共享关系。成功后通过正常同步刷新结果与统计，当前打开的来源笔记不会被副本覆盖。

重开助手时优先恢复已有活动会话（待确认优先），同步恢复原模型和原授权范围，并显示是否含正文；不会自动发送新请求。避免未确认的跨笔记任务在刷新后隐藏、占用笔记。已有提案应先接受、拒绝或清空，再发起新的任务。

## 验证和待完成项

AI 改写正文的 BlockExternalMedia 随 API2 同步写入个人及共享 SQLite 缓存，复制与冲突副本继承，旧响应不得清除已有保护。缓存升级至内部 schema 7，不改变应用版本。共享前端默认阻止外部资源，显示目标站点后才允许本次预览加载外部图片；刷新重置许可。带保护的富文本用源码编辑，保留原始内容。`node frontend/tests/ai-media.mjs` 在服务端仓库根目录执行，覆盖 Web/Desktop 两种模式；桌面完整 Go 回归已通过。

`go test -race ./webapi` 覆盖账户绑定、原样 JSON、ID 转换、同步前置、迟到响应隔离和原凭据取消。共享前端使用 `GEMSNOTE_AI_TEST_DESKTOP=true node frontend/tests/ai.mjs` 验证 UI 与 bridge 合同（API 测试桩）。

已增加本人笔记本/共享笔记分页转发、服务端 ID 及 JSON scope 不被 bridge 修改的测试；共享前端浏览器回归覆盖逐篇共享勾选、只读范围恢复、改变范围后新建会话、复制确认及结果 ID 刷新。Go 测试覆盖其他来源笔记和目标笔记本 dirty、正文差异、笔记本映射变化、保存并发保护，以及副本 USN 与来源分离。完整应用的真实服务端回归和发布打包仍待完成。构建需要匹配的相邻共享 frontend；已发布 Release 尚不包含此功能。版本保持 1.1.0，不自动修改 tag 或发布。

## 真实服务端与 SQLite 联调

`webapi/ai_live_test.go` 使用真实 API2 登录、生产 Handler/SyncService、临时磁盘 SQLite 和本地模拟模型，接到服务端的独立 PostgreSQL/Redis/AI worker。测试显式种入不同本地/服务端 ID 的有效映射，验证准备阶段上传 dirty 数据、批准前本地修改保护、重复批准、批准结果及 BlockExternalMedia 拉取，以及切换账户后取消旧任务并结束旧 SSE。

`tests/ai-live.mjs` 通过 Chromium 操作实际构建的 Vue 页面和同一个 bridge，不拦截或模拟应用 API。覆盖本地自动保存不会直接改服务端、AI 前置同步、流式提案、批准后 USN/正文/保护标记回到 SQLite，以及副本下载到目标笔记本、原笔记保持不变。HTTP 测试层补上 Wails 平时提供的静态资源服务；这不是原生 WebKit 窗口或安装包验收。

联调中发现并修复通用 bridge 对“application/json 请求头 + 无正文 GET”的错误拒绝。配置读取和任务轮询使用这一形式；空 GET 现在可以通过，空/非法 JSON 写入及非法 GET 正文仍被拒绝，已有独立回归。最终 `go test -race ./...` 已通过。

需有匹配的服务端和 Desktop 开发工作区，并先按[服务端 AI 测试说明](https://github.com/gemsnote/gemsnote/blob/main/docs/development/AI_IMPLEMENTATION.md#测试)准备 Docker、Python 测试依赖、前端依赖和 Chromium。从服务端仓库根目录执行：

```bash
bash desktop-app/build-frontend.sh
docker build -t gemsnote:ai-development .
GEMSNOTE_AI_E2E=1 \
GEMSNOTE_AI_TEST_IMAGE=gemsnote:ai-development \
GEMSNOTE_AI_TEST_SERVER_USER=10001:10001 \
GEMSNOTE_AI_TEST_SCHEMA=1 \
GEMSNOTE_AI_TEST_DESKTOP_LIVE=1 \
GEMSNOTE_AI_TEST_DESKTOP_BROWSER=1 \
python3 scripts/test-ai.py
```

当前联调针对 Linux。脚本创建一次性账号和临时凭据清单，仅接受回环地址及随机标记的测试笔记；SQLite、文件及 XDG 数据均写临时目录。不会打开现有桌面数据库、启动已部署实例或访问实际模型供应商。仅运行普通 Go 测试时，该 live 用例会明确跳过，不能把这个跳过计为联调通过。

## 模型协议配置

配置页面读取服务端 `AI.Protocols`，显示其支持的协议、默认版本地址和思考模式；当前开发版提供 OpenAI Chat Completions 与 Anthropic Messages。选择协议仅调整对应的默认地址，用户填写的自定义地址保留。模型候选及精确 ID 的等级由服务端下发，用户也可按供应商实际支持填写其他 ID；不在客户端猜测。密钥仅提交到服务端，成功后清空输入；编辑时留空保留原密钥，不自动执行连接测试。

OpenAI 未收录模型只提供“模型默认”，不附加思考参数，模型仍可能推理。已核对的 GPT-5.4 及对应精确快照可选模型默认、关闭、低、中、高、极高；界面按服务端 models 规则显示，切换为未知模型后移除不支持的等级并恢复默认。候选并不表示当前密钥有访问权限。Messages 的 Sonnet 5 与 Opus 5.5 已增加模型默认及低/中/高/极高/最高，Sonnet 5 还可关闭；Opus 5.5 不显示关闭。配置与实际原生映射均由服务端验证，私有思考和签名仅在服务端任务中接续，客户端不会收到这些块。部署者仍需允许相应模型 origin，客户端不直接调用模型供应商。

真实链路另通过 `GEMSNOTE_AI_TEST_REASONING=low`：隔离脚本将同一模型 ID/等级绑定到各端测试清单，客户端自行创建对应配置并经正常 API2/worker 完成任务，模拟供应商验证 low 未被省略。仍只使用本机模拟模型及临时数据，不代表真实模型密钥或完整原生设备验收。

自适应思考已通过实际 bridge/磁盘 SQLite/Chromium 与非 root 服务端镜像联调，内部思考和签名不进入 bridge 响应。Linux 原生基本流程现已单独验证，见下文；不将 Chromium 证据扩大为未实际执行的原生富文本、选区和摘要交互。


## 富文本结构化提案

在本人富文本笔记明确授权当前全文且未选择片段时，服务端可提出文本节点替换及安全区块追加；界面以纯文本显示每项原文与新文，保持原有格式，不把 HTML 当作可执行差异。确认继续使用现有批准与本地缓存刷新流程。仅授权选区时仍只读，不开放任意 HTML、排版属性或媒体修改。

合同及限制由 [服务端 AI 文档](https://github.com/gemsnote/gemsnote/blob/main/docs/development/AI.md) 维护。此开发能力尚未发布，不修改应用版本或现有标签。


富文本新增真实服务端 bridge 验证：从 SQLite 中的富文本准备版本，生成/批准结构化操作后按结果 USN 刷新，确认 HTML 原有结构、IsMarkdown=false、资源保护及本地非 dirty 状态均保持正确。完整桌面 Go 回归和共享前端构建通过；富文本的 WebKit 原生交互与安装包仍待验证。


## 跨模型摘要接续

换模型后默认从空白会话开始；也可点击“用摘要接续”，参考原会话的公开文本，手工编辑并确认摘要。确认仅创建新会话，不调用付费模型；再次发送才执行任务。取消不迁移内容，失败保留摘要供重试。原会话须先完成或拒绝待确认提案；授权范围与引用版本保持不变，涉及当前全文时保留相应授权。

恢复会话后显示已确认摘要。原会话与新会话相互独立；清除新会话会删除其摘要和继承引用。私有思考、签名、工具载荷和凭据不接续。具体协议和安全规则见 [服务端 AI 文档](https://github.com/gemsnote/gemsnote/blob/main/docs/development/AI.md)。当前为用户确认文本接续，没有自动语义摘要生成功能，尚未发布。


摘要接续已通过实际 bridge/磁盘 SQLite/Chromium 与非 root 服务端镜像联调：用户确认后建立新会话，再发送时从 Messages 切换至 OpenAI，旧签名和工具载荷不进入新请求。完整 Go 回归通过；另以 production/webkit2_41 编译独立临时 Linux 二进制，未覆盖已有安装包。摘要接续的 WebKit 原生操作与完整安装包仍待验收。


## Linux 原生流式与窗口验证

Linux WebKit 对本地自定义协议的 fetch 响应可能整体缓冲。桌面端现由 `StartAIStream` 捕获当前账户并读取相同 API2 SSE，经 Wails 事件传给共享前端。监听先于订阅注册，每次订阅独立标识；关闭面板、切换账户或退出会取消请求，迟到事件被丢弃。事件中不携带令牌或模型密钥。Web 不使用此桥接。

可在服务端一次性测试环境中设置 `GEMSNOTE_AI_TEST_DESKTOP_NATIVE=1`，同时显式指定 `GEMSNOTE_AI_NATIVE_BINARY`（production/webkit2_41 临时二进制绝对路径）和 `GEMSNOTE_AI_NATIVE_TOOLS`（含 Xvfb、xdotool 的目录）。还需要系统 GTK3/WebKit2GTK 4.1、Python GI/AT-SPI、D-Bus、xauth 和 ImageMagick。二进制应先使用当前共享前端构建，不能以旧的发行包代替。

`tests/ai-native.py` 仅接受脚本提供的本机临时清单和专用测试账号；它使用独立 D-Bus、带授权的 Xvfb、临时 XDG 数据目录及软件渲染，不读取真实账号或已有缓存。实际测试用原生输入/按钮及可访问性树，检查 UI 登录与初次同步、任务运行中可见的部分回答、确认前服务端不变、接受后正文/USN 和真实 SQLite 缓存刷新。失败时只保留包含自建测试数据的截图，不保留凭据缓存。没有安装到用户桌面或覆盖应用。

已通过 OpenAI 与 Messages（low、自适应私有思考）本机模拟供应商的真实 Wails/WebKit 流程。此证据限 Linux 基本流程；原生富文本/选区/摘要/外部资源完整组合、Windows/macOS 及安装包仍需验证，不代表实际付费供应商验收。
