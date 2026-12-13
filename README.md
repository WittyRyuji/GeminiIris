<p align="center">
  <img src="docs/iris_preview.jpg" alt="GeminiIris — Iris Live Desktop Pet" width="220" style="border-radius: 18px;" />
</p>

<h1 align="center">GeminiIris</h1>

<p align="center">
  <strong>Frameless Transparent 3D Cel-Shaded Live Desktop Pet &amp; Google Antigravity Companion</strong><br/>
  无边框透明实时抠像桌宠 · 深度原生支持 Google Antigravity 生命周期联动 · 碧蓝航线级分区 L2D 交互
</p>

<p align="center">
  <img alt="Platform" src="https://img.shields.io/badge/Platform-Windows%2010%2F11%20x64-0078D6?logo=windows" />
  <img alt="Pure Go" src="https://img.shields.io/badge/Core-Pure%20Go%20%2B%20Wails%20v3-00ADD8?logo=go" />
  <img alt="Antigravity" src="https://img.shields.io/badge/Antigravity-MCP%20%2B%20Lifecycle%20Hooks-7C6AF6" />
  <img alt="License" src="https://img.shields.io/badge/License-MIT-green" />
</p>

---

## ✨ 特性亮点 | Features

- **原生支持 Google Antigravity（AGY）状态联动**
  - 通过 Antigravity `hooks.json` 生命周期钩子与纯 Go MCP 服务，实时感知 Agent 状态：
    - `Working`（思考/调用工具）：坐上深蓝金纹巴洛克扶手椅展开星盘推演；
    - `Asking`（等待用户决策）：切换疑问姿态并弹出选项气泡（点击选项一键复制）；
    - `Done`（任务完成）：优雅收椅微笑 + 语音提醒，4.8 秒后平滑回落 `Idle`；
    - `Error`（执行异常）：低头扶额告警气泡。
- **纯 Go + Wails v3 无边框全透明桌宠（零运行依赖）**
  - `CGO_ENABLED=0` 静态编译双 `.exe`（无需安装 Go / Node / Python / FFmpeg，开箱即用）。
  - WebGL2 实时 `#00FF00` 色度键抠像 + 去绿溢色 + `texSubImage2D` 显存复用 + 像素级鼠标穿透（空白透明处完全不影响桌面正常点击）。
- **星光光点瞬移 & 多形态桌面停靠**
  - **星光瞬移特效**：回工位、趴窗顶、趴任务栏、趴屏边时，在 GPU 着色器内旋聚成紫白星光光点沿抛物线飞抵目标并绽放展开。
  - **趴窗顶实时跟随 + 自适应无级缩小**：按 Z 序锁定当前前台应用窗口，随窗口拖动/缩放实时贴顶跟随；顶部空间收紧时以双手为锚点在 GPU 内自动缩小并启用 5-tap RGSS 抗锯齿，绝无毛刺与裁切。
  - **记忆工位 + 停靠微调**：自动记住你上次拖放的物理坐标（多 DPI 零漂移）；趴边/趴栏/趴窗顶时支持沿边缘滑动微调，用力拽出即脱离回自由拖动。
- **碧蓝航线级 L2D 分区点击互动 & 活人感气泡**
  - 6 大像素级精准点击区（**猫耳与白鸢尾花 / 头顶摸头 / 胸口 / 手与袖口 / 尾巴 / 腿环短靴**），每区配套专属 4–8 秒无缝衔接动画（含亚丝娜风格冷眼护胸、害羞抱尾等完整表演）。
  - **点胸口彩蛋**：演到侧身护胸高潮处直接聚成星光光点赌气逃去贴屏边气鼓鼓偷看；
  - **1 分钟内连戳 ≥ 15 次**：触发专属害羞逃跑态躲去屏边；非点胸点击自动推迟下次随机活动 ≥ 60 秒；
  - **10% 德语小声嘀咕彩蛋** + 中德双语语音提醒（单一「语音提醒」开关统一控制）；
  - **防出屏智能气泡**：实时感知窗口四边屏幕安全留白，按姿态贴近头顶或爪下显示，绝不切字。
- **偏好设置面板（持久化）**
  - 右键菜单「偏好设置…」可直接调整 **随机活动频率**（很安静 8–15 分 / 从容 4–8 分 / 适中 2–4 分 / 活泼 1–2 分）以及 **自称 `%Self%`** / **用户称谓 `%User%`**，所有互动台词即时生效。

---

## 🚀 快速安装 | Quick Install (Windows 10/11 x64)

### 方式 1：PowerShell 一键在线安装（推荐）

打开 PowerShell，直接运行：

```powershell
irm https://raw.githubusercontent.com/WittyRyuji/GeminiIris/main/scripts/install.ps1 | iex
```

脚本会自动从最新的 [GitHub Release](https://github.com/WittyRyuji/GeminiIris/releases) 下载便携版、校验 `SHA-256`、安装到 `%USERPROFILE%\.gemini\config\plugins\iris-companion` 并立即启动桌宠（已有 `pet_prefs.json` 偏好会自动保留）。

### 方式 2：下载 Release 便携包（离线 / 绿色携带）

1. 前往 [Releases](https://github.com/WittyRyuji/GeminiIris/releases) 下载 `GeminiIris-v1.0.0-windows-amd64.zip` 并解压。
2. **接入 Antigravity 插件**：在解压目录运行 `.\install.ps1`（或右键使用 PowerShell 运行）。
3. **免安装绿色单跑（不装 Antigravity 也能用）**：直接双击 `iris-companion\bin\iris-pet.exe` 即可独立运行完整桌宠。

### 方式 3：从源码构建

需要 Go `1.24+`（无需 CGO / GCC）：

```powershell
git clone https://github.com/WittyRyuji/GeminiIris.git
cd GeminiIris
.\scripts\build.ps1
.\scripts\install.ps1
```

---

## 🎮 启动与使用 | How to Start & Use

### 1. 在 Google Antigravity 中启动（完整状态联动）

1. 完成安装后，**重启 Antigravity**（或在 Antigravity `Plugins Manager` 中刷新并确认 `GeminiIris Companion` 已启用）。
2. Antigravity 会自动加载：
   - **MCP Server**（`iris-companion_companion`）：提供 `open_iris_pet`、`open_iris_companion`、`iris_set_state` 工具；
   - **Lifecycle Hooks**（`hooks.json`）：自动在思考、工具调用、提问、结束时推送状态到 `http://127.0.0.1:47921`。
3. 唤起桌宠的两种方式：
   - 直接在 Antigravity 对话框里输入：**「打开 Iris 桌宠」**（触发 `open_iris_pet`）；
   - 或手动双击 `%USERPROFILE%\.gemini\config\plugins\iris-companion\bin\iris-pet.exe`（可创建桌面快捷方式或放入 `shell:startup` 开机自启）。

### 2. 日常交互操作

| 操作 | 效果 |
| --- | --- |
| **左键轻点角色不同部位** | 触发对应 L2D 表情动作 + 活人感对话气泡（10% 概率附带德语小声嘀咕） |
| **左键拖动（自由态）** | 自由移动工位，松手自动记忆当前物理坐标 |
| **左键拖动（趴边/趴窗顶/趴任务栏）** | 沿停靠边缘微调位置；向桌面内侧大幅拉出即可脱离回自由站立 |
| **右键点击角色** | 打开紧凑菜单：语音开关、遛弯/趴边开关、始终置顶、遛弯/趴屏边/趴窗顶/趴任务栏/回工位、小/中/大体型、**偏好设置…**、收到托盘、退出 |
| **系统托盘图标** | 隐藏/显示桌宠、状态动作预览、完全鼠标穿透模式、重置右下角、退出 |

### 3. 卸载

```powershell
.\scripts\uninstall.ps1                # 卸载插件但保留个人偏好 pet_prefs.json
.\scripts\uninstall.ps1 -RemovePrefs   # 彻底清除插件与个人偏好
```

---

## 🏗️ 项目结构 | Architecture

```text
GeminiIris/
├── plugin.json                 # Antigravity 插件清单
├── mcp_config.json             # 零硬编码可移植 MCP 配置 (${PLUGIN_ROOT}/${PLUGIN_DATA})
├── hooks.json                  # Antigravity 生命周期钩子 (SessionStart/PreInvocation/PreToolUse/PostToolUse/Stop)
├── assets/
│   ├── video/green_*.mp4       # 24 条 720p 纯绿幕 (#00FF00) 动画素材
│   ├── anchors/P_Green_*.jpg   # 11 张 720p 绿幕关键帧原图（便携包仅打包运行时兜底帧 P_Green_Idle.jpg）
│   ├── audio/*.wav             # 7 条中德双语语音提示 (24kHz PCM)
│   ├── logo.jpg                # 插件图标
│   └── companion.html          # Antigravity 侧边栏伴随页
├── src/
│   ├── main.go / mcp.go / server.go / state.go  # 纯 Go MCP Server + 状态机 + 钩子转发 (127.0.0.1:47921)
│   └── pet/
│       ├── main.go             # Wails v3 透明桌宠控制器 + 独立回环 TCP SSE + 星光瞬移 + 窗顶追踪
│       ├── hit_windows.go      # Win32 Z 序窗口识别 / DWM 可见边框 / 高精度时钟 / 像素级穿透
│       ├── pet_ui.html         # WebGL2 实时抠像 + RGSS 抗锯齿 + 星光瞬移着色器 + L2D 交互引擎
│       └── pet_test.go         # SSE 推流、设置持久化、自适应窗顶缩放与防出屏内边距单元测试
└── scripts/
    ├── build.ps1               # 纯 Go 自动化测试与构建
    ├── install.ps1             # 一键在线 / 便携包 / 源码安装脚本
    ├── uninstall.ps1           # 一键清理脚本
    └── package_release.ps1     # 一键打包便携 Release Zip + SHA256SUMS.txt
```

---

## 📄 License

[MIT](LICENSE) © 2026 [WittyRyuji](https://github.com/WittyRyuji)
