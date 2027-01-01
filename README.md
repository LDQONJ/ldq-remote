<div align="center">

<img src="./docs/logo.svg" alt="LDQ Remote Logo" width="88" />

# LDQ远程

**P2P 跨平台远程桌面 · 支持串流 / RDP · 支持自建中继**

[![GitHub Release](https://img.shields.io/github/v/release/LDQONJ/ldq-remote?include_prereleases&style=flat-square)](https://github.com/LDQONJ/ldq-remote/releases)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg?style=flat-square)](./LICENSE)
[![Platforms](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux%20%7C%20Android%20%7C%20Linux%20Relay-black?style=flat-square)](#快速上手)

</div>

<p align="center">
  <img src="./docs/images/banner.png" alt="LDQ Remote Preview" width="820" />
</p>

**LDQ远程** 是一套面向个人与自建节点场景的跨平台远程桌面方案，包含 **Windows 客户端**、**macOS 客户端**、**Linux 客户端**、**Android 客户端** 与 **Linux 中转服务端**。

> [!IMPORTANT]
> **合规使用提示**：本项目仅用于个人设备远控、授权技术支持与跨端协作等合法场景，**严禁将本项目源码、构建产物或公共 P2P 节点用于电信网络诈骗、未经授权接入或控制他人设备等任何违法违规活动**。详见文末[合规使用与免责声明](#合规使用与免责声明)。
---

### 快速上手

1. **下载安装**：前往 **[GitHub Releases](https://github.com/LDQONJ/ldq-remote/releases)** 下载对应安装包，**[安卓端](https://github.com/LDQONJ/ldq-remote/releases/tag/android-v0.3.10)**、**[Windows 端](https://github.com/LDQONJ/ldq-remote/releases/tag/windows-v0.3.10)**、**[macOS 端](https://github.com/LDQONJ/ldq-remote/releases/tag/darwin-v0.3.10)**、**[Linux 端](https://github.com/LDQONJ/ldq-remote/releases/tag/linux-v0.3.10)**。
2. **Windows 被控端**：首次安装启动时自动配置服务并运行。
3. **macOS 被控端**：需要授予 **录屏与系统录音**、**辅助功能** 两项系统权限。
3. **Android 被控端**：需要授予 **无障碍服务** 等系统权限。
4. **配对设备**：被控端点击「+ 添加设备」并选择「本机配对码」，控制端点击「+ 添加设备」、勾选中转节点（局域网配对可不选）、输入配对码或扫描二维码即可完成配对。
5. **自建中转服务端（可选）**：

**国外服务器**：
```sh
curl -fsSL https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh
```
**国内服务器**：
```sh
curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh -s -- --mirror https://ghfast.top/
```

<details>
<summary>中转端常用命令</summary>

- **查看已安装版本、密钥与运行状态**：
  ```sh
  sudo ldq-relay status
  ```
- **修改服务参数**（修改后会自动重启服务）：
  ```sh
  # 修改端口与密钥
  sudo ldq-relay config --port 34880 --token "你的密钥"

  # 1C1G 小内存仅启用 P2P 打洞并调整容量参数
  sudo ldq-relay config --p2p-only --max-rooms 4096 --max-replay-cache 262144
  ```
- **启停服务 / 查看日志 / 在线升级 / 卸载**：
  ```sh
  sudo ldq-relay restart           # 支持 start / stop / restart
  sudo ldq-relay logs              # 实时跟踪运行日志
  sudo ldq-relay upgrade           # 从 GitHub 在线升级（保留密钥与配置，默认沿用已保存 --mirror）
  sudo ldq-relay uninstall --purge # 卸载服务（加 --purge 连同 /etc/ldq-remote-relay 配置与日志移除）
  ```
- **防火墙注意**：如部署在云服务器，请在云控制台安全组放行对应 **UDP 端口（默认 `34880/udp` 以及 `34881/udp`）**。
- **安装时即指定参数**（适合自动化初始化）：
  ```sh
  curl -fsSL https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh -s -- --port 34880 --token "你的密钥" -y
  ```

</details>

---

### 功能亮点

- **多平台支持**：提供安卓客户端、Windows 客户端、macOS 客户端以及 Linux 中转服务端，三个客户端均可互相远程操作。
- **双模式远控**：支持串流模式与RDP模式。
- **麦克风重定向** 支持把本机默认麦克风传给 Windows 被控端，默认关闭，可独立于声音播放使用。
  - **串流** 支持 Windows、Android、macOS 和 Linux 桌面主控。连接后在远控面板「更多设置」开启，远端应用选择 **CABLE Output** 作为麦克风。仅本次会话生效，进入仅观看、悬浮小窗、断线或 Android 退到后台时关闭。
  - **Windows 安装版** 自动配置 [VB-Audio 的 VB-CABLE](https://www.vb-cable.com/) 虚拟音频驱动（捐赠软件，欢迎支持），已安装则跳过。首次安装后请根据提示重启。被控端用便携版时需自备该驱动。
  - **RDP** 支持 Windows 和 Android 主控，通过系统录音重定向工作，无需 VB-CABLE。在设备「更多设置」开启，重新连接后生效。选项随设备保存，远端系统策略需允许录音重定向。
- **快捷配对**: 可通过二维码或者配对码一键完成配对。
- **虚拟局域网支持**: 自动检测并连接已建立的虚拟局域网中的其他设备，支持 Easytier、Tailscale 等组网工具。
- **全键盘按键拦截**: 远控时接管所有快捷键，不会触发主控端快捷键。
- **安卓端沉浸式鼠标**: 安卓端连接物理鼠标远控时鼠标指针不会触发系统手势。
- **安卓端全屏触控板**: 简单好用的手势即可实现各种鼠标操作。
- **安卓端 Windows 原生触控**: 还原 Windows 上原生的触控手势。
- **安卓端 Windows 原生手写笔**: 支持安卓手写笔，可实现悬停、压感、侧键橡皮擦等功能。
- **自动解锁与锁定**: 连接时可自动输入密码解锁windows（密码本地加密存储），断开连接时自动锁定windows。
- **多显示器支持**: 远控时可随时切换显示其他显示器画面。
- **隐私屏**: 远控时关闭被控端物理显示器。
- **无线副屏**: 安卓设备可以作为windows的扩展副屏使用。
- **悬浮小窗**: 安卓端可切换为小窗模式，支持屏幕边缘贴靠，双击缩放。
- **仅观看模式**: 开启后不响应操作，仅播放远控画面。
- **端口转发**: 支持双向端口转发映射。
- **文件传输**: 支持双向文件访问与传输。
- **远程终端**: 无需串流即可使用被控端的终端命令行，带后台保活以及多端同步，特别优化 TUI 程序使用体验。

---

### 安全性

- **SPAKE2 零知识配对**：通过「二维码」或「配对码」完成设备配对，自动交换强随机房间密钥并下发主机配置。
- **mTLS 双向证书指纹锁定**：主机与客户端各自持久化 TLS 身份证书，默认启用严格白名单模式，未绑定指纹的设备在 TLS 握手阶段直接拒绝。
- **服务端隐身防护**：中转服务端支持 HMAC-SHA256 鉴权、180 秒窗口防重放缓存与连续失败 IP 静默拉黑机制，防止未授权扫描与重放攻击。

<!--
📸 分端功能截图预留位（建议放到 docs/images/ 后取消注释）：

### 界面预览

| Windows 控制端 & 配对 | Android 移动端 & 设置 |
| :---: | :---: |
| <img src="./docs/images/windows-console.png" alt="Windows 控制台" width="420" /> | <img src="./docs/images/android-home.png" alt="Android 首页" width="240" /> |

| 远程直连 / 操控画面 | 无线副屏扩展 |
| :---: | :---: |
| <img src="./docs/images/remote-session.png" alt="远程桌面会话" width="420" /> | <img src="./docs/images/extend-display.png" alt="无线副屏" width="420" /> |
-->

---

### 架构概览

```mermaid
flowchart LR
  subgraph Client["控制端（Windows / Android）"]
    UI["安卓客户端"]
    Viewer-Windows["Windows 客户端"]
    Viewer-macOS["macOS 客户端"]
  end

  subgraph Net["中转服务端（UDP 双栈 + QUIC）"]
    Relay["Linux 中继与打洞服务\n(ldq-remote-relay)"]
  end

  subgraph Host["Windows/macOS 被控端"]
    Svc["ldq-remote-service\n(后台常驻服务)"]
    Streamer["ldq-remote-streamer\n(Windows/macOS 串流捕获)"]
    RDP["Windows RDP"]
  end

  Client <-->|"配对 / 中转"| Relay
  Relay <-->|"注册 / 中转"| Svc
  Client <-->|"打洞后 P2P 直连优先"| Svc
  Svc <--> Streamer
  Svc <--> RDP
```

---

### 仓库结构

```text
.
├── app/                              # Android 客户端源码
├── docs/                             # 项目 Logo 与文档展示图片资源
│   └── images/                       # README 横幅等静态图片资源
├── gradle/                           # Android Gradle 依赖目录与 Wrapper
│   └── wrapper/                      # Gradle Wrapper 启动脚本与配置
├── tools/
│   ├── build.ps1                     # 全平台统一构建脚本
│   ├── ci/                           # 发布清单生成、macOS 打包签名脚本与测试
│   ├── deploy/                       # Linux 中转服务一键部署脚本
│   ├── ldq-remote-installer/         # Windows 原生 Win32/LZMA2 自研安装器、卸载器与打包工具
│   ├── ldq-remote/                   # Windows / macOS Wails 桌面控制台与前后端资源
│   ├── ldq-remote-service/           # Go 核心隧道、打洞、中继、配对、副屏与 Android JNI
│   ├── ldq-remote-streamer/          # Windows C++ 串流捕获、编码、音频与输入注入服务端
│   ├── ldq-remote-streamer-macos/    # macOS Swift/ObjC 原生串流支持
│   │   ├── Sources/
│   │   │   ├── CLdqMacVDD/           # macOS 虚拟显示器 Objective-C 桥接层
│   │   │   ├── LdqStreamerCore/      # macOS 串流协议、键位映射与核心逻辑库
│   │   │   ├── ldq-remote-streamer/  # macOS 原生被控串流服务端
│   │   │   └── ldq-remote-viewer/    # macOS 原生直连远控窗口
│   │   ├── Support/                  # macOS Bundle Info.plist 与应用图标资源
│   │   └── Tests/                    # LdqStreamerCoreTests 单元测试
│   ├── ldq-remote-viewer/            # Windows C++ 远控窗口
│   └── p2p-probe/                    # 独立 P2P / NAT 类型探测工具
├── .github/
│   └── workflows/
│       ├── macos-ci.yml              # macOS CI 测试、构建与预览包打包流水线
│       └── release.yml               # 多端自动化构建、签名与清单发布流水线
├── VERSION                           # 默认基准版本号文件
├── versions.json                     # 各端独立版本号清单
├── THIRD_PARTY_NOTICES.md            # 第三方开源库与驱动许可声明
└── LICENSE                           # GNU GPLv3 开源协议
```

---

### 从源码构建

项目提供统一构建脚本 [tools/build.ps1](./tools/build.ps1)（构建产物位于 `dist/`），不同目标所需主要环境如下：

- **Linux Relay**（Go 1.26+）：
  ```powershell
  ./tools/build.ps1 -Target linux-amd64
  ./tools/build.ps1 -Target linux-arm64
  ```
- **Windows 客户端与被控端**（Go 1.26+、MSVC x64 / ARM64 使用 Zig C++ 工具链、7-Zip；`amd64` 打包会自动联网校验下载 Parsec VDD；自研原生安装器已不再依赖 Inno Setup）：
  ```powershell
  ./tools/build.ps1 -Target windows-amd64
  ./tools/build.ps1 -Target windows-arm64
  ```
- **Android 客户端**（JDK 17、Android SDK + NDK `27.2.12479018`、Go 1.26+）：
  ```powershell
  ./tools/build.ps1 -Target android-arm64 -AndroidVariant release
  ```

更多分端发布与清单逻辑可参考 [.github/workflows/release.yml](./.github/workflows/release.yml)。

---

### 合规使用与免责声明

1. **合法授权原则**：**LDQ远程** 定位为个人自用的跨平台远程桌面与跨端协同工具，所有受控端均需经设备所有者知情、主动配对及系统权限明确授权后方可使用。
2. **严禁违法用途**：严禁任何人使用本项目的源代码、编译产物、文档或相关网络节点从事以下行为：
   - 电信网络诈骗、诱导或胁迫他人开启屏幕共享、远程控制；
   - 未经设备所有者明确授权，擅自访问、控制、窃取他人计算机或移动设备数据；
   - 任何违反使用者所在地法律法规的网络活动。
3. **责任边界**：本项目源代码依照 GPLv3 协议向公众开源开放，作者无法对第三方自行编译、修改、部署或使用的行为进行实质控制。任何个人或组织因违规使用本项目或第三方私有节点所产生的一切法律责任与后果，均由实际部署及使用者自行承担，与原项目作者无关。
4. **公共 P2P 节点服务说明**：
   - 官方提供的免费 P2P 节点默认仅用于双端 P2P 穿透打洞协调，不提供大流量画面、文件转发中继，且作者可随时因风控、成本或合规原因调整或下线该公共节点（建议长期使用通过自建中继接入）。
   - 如发现任何房间、设备或 IP 存在涉嫌诈骗、恶意扫描或违规滥用行为，作者有权在不另行通知的情况下封禁其接入，并保留相关运行日志。
5. **违规/滥用反馈**：如发现有人利用本项目的公共节点或分发内容从事违法违规活动，请通过 GitHub Issue 或邮件（`abuse@ldqio.com`）反馈，核实后将第一时间处置。

---

### 开源协议与第三方声明

- 本仓库由项目作者编写的自研源代码遵循 **GNU General Public License v3.0 (GPLv3)** 许可协议发布，详见 [LICENSE](./LICENSE)。
- 项目集成或随包分发的第三方库与驱动（包括 FreeRDP、FFmpeg、OpenSSL、quic-go、Wails、Parsec VDD、MttVDD 等）各自保留其原有许可条款，详见 **[THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)**。其中 `windows-amd64` 安装包内置的 Parsec Virtual Display Driver 属于专有闭源组件，不受 GPLv3 授权，再分发前请留意对应说明。

---

### Star History

<a href="https://www.star-history.com/?repos=ldqonj%2Fldq-remote&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=ldqonj/ldq-remote&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=ldqonj/ldq-remote&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=ldqonj/ldq-remote&type=date&legend=top-left" />
 </picture>
</a>
