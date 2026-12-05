# AI 助手（开发中）

Desktop 与 Web 共用客户端 Agent 和同一套 Vue 助手界面。服务端只通过 `/api2/ai/proxy` 转发模型请求并管理模型配置与密钥。笔记工具在客户端执行，通过本地 bridge 访问 SQLite；AI 功能需要联网，模型密钥不保存在桌面端。服务端配置见[AI 文档](https://github.com/gemsnote/gemsnote/blob/main/docs/development/AI.md)。

## 界面与授权

正文和助手之间使用分隔线，右端 X 收起。回车发送、Alt+回车换行；模型与“每次询问／授权只读／完全授权”位于输入框下。消息可编辑和重发。助手不再显示正文开关、正文片段、笔记本范围或旧任务提案界面。

当前笔记正文由工具按需读取。每次询问模式下，其他笔记与列表读取需要确认；只读授权自动允许读取，写入仍须核对差异。完全授权也先展示差异，再自动保存。移动、删除和共享始终单独确认。

私有笔记或继承私有笔记本的笔记，每篇每次读取均独立授权，不提供记住授权的选项，完全授权也不例外。含私有内容的对话历史再次发送前重新确认。搜索与列表默认排除私有项。锁标记随同步保存在本地缓存；私有开关须联网且对象已上传，成功后更新本地 USN。

## 本地读写与同步

助手先将编辑器内容保存到 SQLite，再读取本地笔记执行工具；发起对话不强制同步。确认修改时检查 USN、正文和元数据，拒绝覆盖同时发生的编辑。接受后的内容保存到本地并标为 dirty，经正常增量或完全同步上传服务端。AI 生成正文启用 BlockExternalMedia，后续普通保存不能取消该保护。

客户端会话按服务器、账户和笔记隔离，关闭组件或切换账户会取消等待，恢复会话后不自动调用模型。服务端不执行客户端工具，不会根据模型输出自行读取笔记或保存内容。

## 模型请求与原生流式桥接

本地 bootstrap 只声明 ProbeSupported，显示工作区不会请求远端 AI。打开助手才读取模型配置。

浏览器环境使用 `/api2/ai/proxy` SSE。Wails WebKit 会缓冲自定义协议响应，因此桌面原生窗口使用 `StartAIProxy` / `CancelAIStream` 和 Wails 事件传递 delta/result。Go 端捕获发起时的服务器地址、账户和 token；注销、切换、停止或收起时中止请求，丢弃迟到数据。JSON 请求原样转发，凭据不写入 URL 或事件载荷。

旧的服务端任务接口仍有独立后端回归，当前助手界面已不使用它们。

## 验证

```bash
go test ./...
# 在完整 Gemsnote 工作区，从 desktop-app 目录执行：
bash build-frontend.sh
cd ../frontend
npm test
GEMSNOTE_AI_TEST_DESKTOP=true node tests/ai-harness.mjs
```

原生流式桥接测试覆盖部分输出、最终工具结果、取消和账号切换；bridge 测试覆盖本地保存、USN、资源保护及后续同步。`tests/ai-live.mjs` 用于一次性服务端、模型测试桩和真实 SQLite 的浏览器联调，不使用实际用户数据。构建不自动调用付费模型，不升级应用版本或发布标签。

## MCP 工具

管理员在 Web 定义公共／个人服务。Desktop「账号 → MCP 服务」先探测当前服务端能力：公共服务直接启用，个人服务填写自己的凭据并验证后启用。凭据仅加密保存在服务端，不存入 SQLite、聊天或日志；停用可保留凭据，清除是单独操作。

助手可缩小本会话的服务／工具范围，通过 `mcp_find_tools`、`mcp_call_tool` 使用同一 API2 网关。只有经管理员审核的只读工具可随只读／完全授权自动执行；未知和外部写操作始终确认。每个私有来源、每次外发均单独确认，模型读取许可不替代 MCP 外发许可。

Go bridge 严格限制当前用户路由并捕获服务器、用户、token；长业务调用使用 `StartMCPCall` 和已有 `CancelAIStream` 的 Wails 原生事件通道。关闭助手、退出或切换账号停止等待并尽力取消，丢弃迟到响应。超时或丢失响应可能已经执行，不自动重试；界面保留调用 ID，可查询结果或在核对外部系统后解除等待。

`webapi/mcp_test.go` 验证转发白名单、原凭据取消及原生结果。真实隔离联调由服务端工作区的 `scripts/test-ai.py` 配合 `GEMSNOTE_MCP_E2E=1 GEMSNOTE_AI_TEST_DESKTOP_LIVE=1` 启用。协议、部署与限制见[服务端 MCP](https://github.com/gemsnote/gemsnote/blob/main/docs/development/MCP.md)。
