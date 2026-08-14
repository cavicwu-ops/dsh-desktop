# DeepSeek Harness 桌面版（Windows 安装包）

把 [deepseek-ai/deepseek-harness](https://github.com/deepseek-ai/deepseek-harness)
封装成普通 Windows 软件：**双击安装 → 生成桌面快捷方式 → 双击打开浏览器图形界面**，
全程无需命令行。

## 成品

| 文件 | 说明 |
| --- | --- |
| `output/DeepSeekHarness-Setup-0.1.0-rc.6.exe` | 单文件安装程序（普通用户交付物） |

安装后布局（免管理员权限，装在当前用户目录）：

```
%LOCALAPPDATA%\Programs\DeepSeekHarness\
├─ DeepSeekHarness.exe    # 启动器：起服务→开浏览器→系统托盘图标
├─ uninstall.exe          # 卸载程序
├─ DeepSeekHarness.ico    # 图标
├─ README.txt
├─ runtime\node.exe       # 便携版 Node.js 运行时（自包含）
└─ app\node_modules\...   # @deepseek-ai/dsh 及其依赖（含前端静态资源）
```

## 给最终用户的一句话说明

双击安装 → 双击桌面「DeepSeek Harness」→ 浏览器自动打开 `http://127.0.0.1:3080` →
在右上角「设置」里填入 [DeepSeek API Key](https://platform.deepseek.com) 即可使用。
详细步骤见安装目录里的 `README.txt`。

## 工作原理

deepseek-harness 官方发布方式为 `npx @deepseek-ai/dsh web`，会在本机 `127.0.0.1:3080`
启动一个浏览器界面（本项目的 `dsh web` 正是启动该界面）。封装做的事：

1. 用官方 npm 包 `@deepseek-ai/dsh`（已编译好的产物，无需从源码构建整个 monorepo）
   加便携版 Node.js 组成自包含运行时；
2. 一个 Go 写的启动器 `DeepSeekHarness.exe` 负责：后台起服务、等端口就绪、自动开浏览器、
   在系统托盘提供「打开界面 / 退出」；
3. 一个 Go 写的安装器把上述文件压缩进单个 Setup.exe，安装到用户目录并创建
   桌面/开始菜单快捷方式、写入卸载信息；
4. 一个 Go 写的卸载器负责清理。

## 从源码重新构建

前置：Go 1.21+、Node.js 22.19+（24.x 已验证）。

```powershell
# 1) 安装 dsh 运行时（npm 缓存默认指向工作区外时，用 --cache 重定向）
npm install --prefix .\app @deepseek-ai/dsh@0.1.0-rc.6 --no-audit --no-fund

# 2) 一键打包（生成图标、编译启动器/卸载器、组装 payload、编译安装器）
powershell -ExecutionPolicy Bypass -File .\build.ps1
```

产物在 `output\`。

> 说明：运行时只打包了 `node.exe`（Windows 上是自包含单文件）。原生依赖
> （`node-pty`、`sharp` 等）都带有 win32-x64 预编译二进制，安装时按 Node 24 的
> ABI（137）自动选择，无需本机编译。

## 目录结构

```
dsh-desktop/
├─ app/                # npm install @deepseek-ai/dsh 的目标目录（构建输入）
├─ assets/             # 应用图标（DeepSeek 鲸鱼标）与「README.txt」
├─ src/
│  ├─ launcher/        # 启动器（Go，托盘图标）
│  ├─ installer/       # 安装器（Go，内嵌 payload.zip）
│  └─ uninstall/       # 卸载器（Go）
├─ tools/
│  └─ render-icon.cjs  # 从 dsh 前端 favicon.svg 渲染应用图标（Node + sharp）
├─ build.ps1           # 一键打包脚本
└─ output/             # 成品 Setup.exe
```

## 已知限制

- 未做代码签名（需要商业证书），首次运行会被 Windows SmartScreen 拦截，
  点「更多信息 → 仍要运行」即可。
- 界面通过默认浏览器访问本地 3080 端口；若端口被占用会启动失败（日志在
  `%LOCALAPPDATA%\DeepSeekHarness\logs\server.log`）。
- 依赖用户自行申请并填写 DeepSeek API Key。
