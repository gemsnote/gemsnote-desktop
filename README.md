# Gemsnote Desktop（珠玑笔记）

**日积字句，终得珠玑。**

Gemsnote Desktop 是支持离线读写的桌面笔记客户端，使用 Go + Wails 重新实现，采用与 Web 共用的 Vue 界面。客户端通过 API2 连接 Gemsnote 服务端，本地使用 SQLite 保存笔记和同步状态。

## 主要功能

- **笔记与整理**：Markdown 和富文本编辑、Mermaid 图表预览、多级笔记本、标签提示与筛选、星标、搜索、时间与标题排序；支持 Ctrl/Command 多选、Shift 连选和批量操作。
- **离线与同步**：已缓存的笔记可离线查看和编辑；提供立即同步、完全同步和清理当前账号缓存后重新下载的重新同步。同步进度可查看、可取消，图片和附件可在后台下载。
- **多账号隔离**：本地缓存按服务端地址和用户 ID 隔离，退出登录保留缓存；未上传修改有同步标记，正文冲突保留副本，元数据冲突以服务端为准。
- **导入与导出**：从目标笔记本导入 Markdown、RTF、DOCX 和 ZIP；读取 Hugo 元数据并保留目录层级。Markdown 导出为 Hugo Markdown，富文本导出为 RTF，笔记本可导出 ZIP。
- **共享**：按用户名或邮箱共享笔记和笔记本，“我共享的”和“共享给我的”按用户分组。收到的原文只读，可复制到本人账号；重复复制可新建或更新，大笔记本分批复制并支持取消。离线仅可访问已缓存的共享内容。
- **回收站与历史**：回收站在侧边树保留笔记本和子笔记本结构，可恢复、永久删除和清空；客户端只缓存回收站标题及元数据，正文保存在服务端。历史优先查询服务端，失败时回退本地编辑历史，本地历史不是完整服务端备份。
- **AI 与 MCP**：全局可移动助手、多会话、服务端会话保存、消息编辑重发、差异确认和上下文压缩；通过服务端模型代理及 MCP 网关执行已授权操作。笔记工具访问本地缓存，接受的修改经正常同步上传，AI 和 MCP 均需联网。
- **账号与隐私**：个人资料、头像、密码、邮箱验证、用户分组、中英文和外观设置；私有笔记及私有笔记本中的笔记，每篇每次 AI 读取均需单独授权。系统管理仅在 Web 提供。

## 下载与使用

从 [GitHub Releases](https://github.com/gemsnote/gemsnote-desktop/releases) 下载对应平台安装包：

- Linux amd64 / arm64：AppImage 或 ZIP。
- macOS Intel / Apple Silicon：DMG。
- Windows amd64：NSIS 安装程序。

安装、首次登录、同步模式、本地数据位置和备份说明见 [快速开始](docs/QUICK_START.md)。客户端需要配套的 [Gemsnote 服务端](https://github.com/gemsnote/gemsnote)。

## 文档

- [快速开始](docs/QUICK_START.md)
- [AI 助手与 MCP](docs/AI.md)
- [开发指南](docs/DEVELOPMENT.md)
- [本地构建与自动发布](docs/RELEASE.md)

应用版本统一在 [api/VERSION](api/VERSION) 维护，最低 API2 协议要求在 [api/API_VERSION](api/API_VERSION) 维护。

## 项目来源与许可证

本客户端在原有笔记产品功能基础上使用 Go + Wails 重新实现，不使用 Electron；界面复用 Gemsnote Web 前端，离线能力由本地 SQLite 和 Go bridge 提供。

项目采用 GNU GPL v2，详见 [LICENSE](LICENSE)，与 [Gemsnote 主仓库](https://github.com/gemsnote/gemsnote) 保持一致。修改和分发时请遵守相关许可证要求。
