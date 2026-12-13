<p align="center">
  <img src="docs/iris_preview.jpg" alt="GeminiIris" width="200" style="border-radius: 16px;" />
</p>

<h1 align="center">GeminiIris</h1>

<p align="center">
  <strong>Windows 无边框透明桌宠 &amp; Google Antigravity 伴随插件</strong><br/>
  Pure Go + Wails v3 · Antigravity 生命周期联动 · 分区 L2D 交互 · 零外部运行依赖
</p>

<p align="center">
  <img alt="Platform" src="https://img.shields.io/badge/Platform-Windows%2010%2F11%20x64-0078D6?logo=windows" />
  <img alt="Pure Go" src="https://img.shields.io/badge/Core-Pure%20Go%20%2B%20Wails%20v3-00ADD8?logo=go" />
  <img alt="Antigravity" src="https://img.shields.io/badge/Antigravity-MCP%20%2B%20Lifecycle%20Hooks-7C6AF6" />
  <img alt="License" src="https://img.shields.io/badge/License-MIT-green" />
</p>

---

## 功能展示 | What It Does

### 1. Google Antigravity 状态实时联动

通过 Antigravity `hooks.json` 生命周期钩子与纯 Go MCP 服务，自动跟随 Agent 的真实执行状态切换动作与气泡：

- **Idle（待机）**：自然呼吸待机，按配置的频率偶尔自主遛弯或去屏幕边缘/窗口顶栏停靠；
- **Working（推演 / 调用工具）**：坐上巴洛克扶手椅展开星盘；支持 `fullyIdle` 判断、多会话活跃跟踪与 `1.8s` 防抖，流式中途汇报或后台子代理运行时不会误报完成；
- **Asking（等待决策）**：切换疑问姿态并弹出问题与候选项气泡（点击选项即可复制）；
- **Done / Error（完成 / 异常）**：完成时起身收椅并给出简短回执与可选语音提醒，4.8 秒后回落待机；报错时低头扶额弹出异常详情。

<p align="center">
  <img src="docs/showcase_states.jpg" alt="Antigravity Lifecycle States" width="100%" />
</p>

### 2. 多形态桌面停靠 & 星光瞬移

- **趴窗顶（实时跟随 + 自适应缩放）**：按 Windows Z 序锁定当前前台应用窗口，随窗口拖动和缩放实时跟随；窗口推近屏幕上沿空间不足时，以双手为锚点自动等比缩小。
- **趴任务栏 / 趴左右屏边**：按物理像素 DPI 精确对齐任务栏上沿与左右屏边，侧边支持好奇 / 不耐烦 / 无聊三种表情切换。
- **星光光点瞬移**：在回工位、趴窗顶、趴任务栏、趴屏边等位置切换时，聚成星光光点沿抛物线飞抵目标并展开。
- **记忆工位与停靠微调**：自动记住上次拖放的物理坐标；处于停靠态时可沿边/沿栏微调位置，向桌面内侧大幅拉出即脱离回自由拖动。

<p align="center">
  <img src="docs/showcase_docks.jpg" alt="Desktop Docking Modes" width="100%" />
</p>

### 3. 分区 L2D 点击互动 & 自定义偏好

- **6 大精准点击区**：猫耳与白鸢尾花、头顶摸头、胸口、手与袖口、尾巴、腿环短靴，各配独立 4–8 秒完整反应动画与日常对话气泡（10% 概率触发德语小声嘀咕彩蛋）。
- **情绪反馈机制**：
  - 点胸口演到侧身护胸高潮后，会直接星光瞬移贴去屏边气鼓鼓偷看；
  - 每次正常互动后自动将下一次随机活动推迟至少 60 秒，避免互动中途突然跑开；
  - 1 分钟内连续点击 ≥ 15 次会触发害羞逃跑态，躲到屏边冷静。
- **防出屏气泡 & 可配称谓**：气泡实时感知四边屏幕安全留白避免文字裁切；右键 **「偏好设置…」** 可自定义随机活动频率（很安静 8–15 分 / 从容 4–8 分 / 适中 2–4 分 / 活泼 1–2 分）以及自称 `%Self%`、用户称谓 `%User%`。

<p align="center">
  <img src="docs/showcase_l2d.jpg" alt="L2D Touch Interactions" width="100%" />
</p>

---

## 资源占用说明 | GPU & iGPU Compatibility

- **集显 / 轻薄本同样可流畅运行**：WebGL2 上下文显式声明 `powerPreference: "low-power"`（双显卡笔记本优先使用核显，不唤醒独显）；视频解码采用全平台硬件加速的 H.264（Intel UHD / Iris Xe、AMD Radeon 集显与独显均由固定视频解码模块处理），避免透明 WebM 回退到 CPU 软解。
- **按需渲染与轻量内存管理**：仅在视频真正推进新帧（24fps）时通过 `texSubImage2D` 原地刷新纹理，高刷屏不空转重绘；仅常驻 2 条最高频循环片在内存中，切换结束后及时释放非活跃解码器缓冲；收到托盘隐藏时自动暂停解码与渲染循环（近零 CPU/GPU 占用）。

---

## 快速安装 | Installation (Windows 10/11 x64)

### 方式 1：PowerShell 一键安装（推荐）

```powershell
irm https://raw.githubusercontent.com/WittyRyuji/GeminiIris/main/scripts/install.ps1 | iex
```

脚本会自动拉取最新 Release 便携包、校验 `SHA-256`、安装到 `%USERPROFILE%\.gemini\config\plugins\iris-companion` 并启动桌宠（已有 `pet_prefs.json` 设置会自动保留）。

### 方式 2：下载 Release 便携包（离线 / 免安装）

1. 前往 [Releases](https://github.com/WittyRyuji/GeminiIris/releases) 下载 `GeminiIris-v*-windows-amd64.zip` 并解压。
2. **接入 Antigravity**：运行解压目录中的 `.\install.ps1`。
3. **不装 Antigravity 单独使用**：直接双击 `iris-companion\bin\iris-pet.exe` 即可离线运行完整桌宠。

### 方式 3：从源码构建

需要 Go `1.24+`（`CGO_ENABLED=0`，无需 GCC）：

```powershell
git clone https://github.com/WittyRyuji/GeminiIris.git
cd GeminiIris
.\scripts\build.ps1
.\scripts\install.ps1
```

---

## 启动与操作 | Usage

### 配合 Google Antigravity 启动

1. 安装完成后，**重启 Antigravity**（或在 `Plugins Manager` 中刷新并启用 `GeminiIris Companion`）。
2. Antigravity 会自动挂载 MCP 服务（`open_iris_pet`、`open_iris_companion`、`iris_set_state`）与生命周期钩子（本地回环 `127.0.0.1:47921`）。
3. 在对话里直接说 **「打开 Iris 桌宠」**，或手动运行 `%USERPROFILE%\.gemini\config\plugins\iris-companion\bin\iris-pet.exe`（可创建快捷方式或放入 `shell:startup` 开机自启）。

### 常用交互

| 操作 | 说明 |
| --- | --- |
| **左键轻点角色** | 按点击部位触发对应 L2D 反应动画与气泡对话 |
| **左键拖动（自由态）** | 调整工位，松手自动记忆当前物理坐标 |
| **左键拖动（停靠态）** | 沿屏边 / 任务栏 / 窗顶滑动微调；向桌面内侧大幅拉出脱离停靠 |
| **右键点击角色** | 语音提醒开关、遛弯/趴边开关、始终置顶、切换停靠位置、小/中/大体型、**偏好设置…**、收到托盘、退出 |
| **系统托盘图标** | 显示/隐藏、状态动作预览、完全鼠标穿透、恢复右下角、退出 |

### 卸载

```powershell
.\scripts\uninstall.ps1                # 卸载插件，保留个人偏好 pet_prefs.json
.\scripts\uninstall.ps1 -RemovePrefs   # 彻底卸载并删除偏好文件
```

---

## 目录结构 | Repository Layout

```text
GeminiIris/
├── plugin.json                 # Antigravity 插件清单
├── mcp_config.json             # 零硬编码可移植 MCP 配置 (${PLUGIN_ROOT}/${PLUGIN_DATA})
├── hooks.json                  # Antigravity 生命周期钩子配置
├── docs/                       # README 展示图
├── assets/
│   ├── video/green_*.mp4       # 23 条 720p 绿幕动画素材
│   ├── anchors/P_Green_*.jpg   # 11 张关键帧原图（便携包仅含运行时兜底帧 P_Green_Idle.jpg）
│   ├── audio/*.wav             # 7 条中德双语语音提示
│   ├── logo.jpg                # 插件图标
│   └── companion.html          # Antigravity 侧边栏伴随页
├── src/
│   ├── main.go / mcp.go / server.go / state.go  # 纯 Go MCP Server + 状态机 + 钩子防抖
│   └── pet/
│       ├── main.go             # Wails v3 透明桌宠主控 + 本地 TCP SSE + 星光瞬移 + 窗顶追踪
│       ├── hit_windows.go      # Win32 Z 序窗口识别 / DWM 可见边框 / 像素级穿透
│       ├── pet_ui.html         # WebGL2 抠像与按需渲染 + L2D 分区交互引擎
│       └── pet_test.go         # SSE、偏好持久化、自适应缩放与防出屏内边距单测
└── scripts/
    ├── build.ps1               # 纯 Go 编译与单元测试
    ├── install.ps1             # 一键在线 / 便携包 / 源码安装
    ├── uninstall.ps1           # 卸载脚本
    └── package_release.ps1     # 打包便携 Release Zip + SHA256SUMS.txt
```

---

## License

[MIT](LICENSE) © 2026 [WittyRyuji](https://github.com/WittyRyuji)
