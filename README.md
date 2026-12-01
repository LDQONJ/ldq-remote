<div align="center">

<img src="./tools/ldq-remote/frontend/icon.png" alt="LDQ Remote Logo" width="88" />

# LDQ远程

**P2P 跨平台远程桌面 · 支持串流 / RDP · 支持自建中继**

[![GitHub Release](https://img.shields.io/github/v/release/LDQONJ/ldq-remote?include_prereleases&style=flat-square)](https://github.com/LDQONJ/ldq-remote/releases)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg?style=flat-square)](./LICENSE)
[![Platforms](https://img.shields.io/badge/Platform-Windows%20%7C%20Android%20%7C%20Linux%20Relay-black?style=flat-square)](#-下载与部署)

</div>

<!--
📸 封面与界面截图预留位（准备好图片并放入 docs/images/ 后，取消对应注释即可展示）：

<p align="center">
  <img src="./docs/images/banner.png" alt="LDQ Remote Preview" width="820" />
</p>
-->

**LDQ远程** 是一套面向个人与自建节点场景的跨平台远程桌面方案，涵盖 **Windows 客户端/被控端**、**Android 客户端** 与 **Linux 中转服务端**。

---

### 核心功能

- **多平台支持**：提供安卓客户端、windows客户端/被控端、linux 中转服务端。
- **双模式远控**：支持串流模式与RDP模式。
- **快捷配对**: 可通过二维码或者配对码一键完成配对。
- **全键盘按键拦截**: 安卓端与windows端均支持远控时接管所有快捷键，不会触发主控端快捷键。
- **安卓端沉浸式鼠标**: 安卓端连接物理鼠标远控时鼠标指针不会触发系统手势。
- **安卓端全屏触控板**: 简单好用的手势即可实现各种鼠标操作。
- **自动解锁与锁定**: 连接时可自动输入密码解锁windows（密码本地加密存储），断开连接时自动锁定windows。
- **隐私屏**: 远控时关闭被控端物理显示器。
- **无线副屏**: 安卓设备可以作为windows的扩展副屏使用。
- **悬浮小窗**: 安卓端可切换为小窗模式，支持屏幕边缘贴靠，双击缩放。
- **仅观看模式**: 开启后不响应操作，仅播放远控画面。
- ****:
...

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
    Viewer["Windows 客户端"]
  end

  subgraph Net["中转服务端（UDP 双栈 + QUIC）"]
    Relay["Linux 中继与打洞服务\n(ldq-remote-relay)"]
  end

  subgraph Host["Windows 被控端"]
    Svc["ldq-remote-service\n(后台常驻服务)"]
    Streamer["ldq-remote-streamer\n(串流捕获)"]
    RDP["Windows RDP"]
  end

  Client <-->|"配对 / 中转"| Relay
  Relay <-->|"注册 / 中转"| Svc
  Client <==>|"打洞后 P2P 直连优先"| Svc
  Svc <--> Streamer
  Svc <--> RDP
```

---

### 下载与部署

#### 1. Windows 与 Android 客户端

前往 **[GitHub Releases](https://github.com/LDQONJ/ldq-remote/releases)** 下载对应安装包：

- **Windows 端**：提供 `windows-amd64` 与 `windows-arm64` 的安装程序（`*-setup.exe`）及免安装便携包（`*-portable.zip`），同时包含被控端服务与控制端查看器。
- **Android 端**：下载 `*-android-arm64.apk`（支持 Android 8.0 及以上 `arm64-v8a` 设备）。

> 已安装的 Windows / Android 客户端可在应用「设置 → 版本与更新」中直接检查并下载官方最新单端更新；国内网络环境可在更新卡片中配置 GitHub 加速镜像前缀。

#### 2. Linux 中转服务端一键部署

提供一键部署脚本 [tools/deploy/install-relay.sh](./tools/deploy/install-relay.sh)，兼容主流 Linux 发行版，自动完成架构识别、SHA-256 校验、UDP 内核缓冲调优、`ufw` / `firewalld` 端口放行，并将 `ldq-relay` 管理命令写入 `PATH`。

**默认完整中继部署：**

```sh
curl -fsSL https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh
```

**使用 GitHub 加速镜像（国内服务器）：**

```sh
curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh -s -- --mirror https://ghfast.top/
```

**仅作 P2P 打洞节点部署（关闭中继流量转发）：**

```sh
curl -fsSL https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh -s -- --p2p-only
```

<details>
<summary>常用运维与调参命令（部署后可直接使用 ldq-relay，点击展开）</summary>

安装脚本会自动将 `ldq-relay` 命令安装到 `/usr/local/bin/ldq-relay`（若不在 `PATH` 则额外创建 `/usr/bin/ldq-relay` 软链），部署后可直接在终端执行短命令，无需每次再贴 `curl`：

- **查看已安装版本、密钥与运行状态**：
  ```sh
  sudo ldq-relay status
  ```
- **离线修改参数**（保留已有密钥，修改后自动重启服务）：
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
- **防火墙注意**：如部署在云服务器，请在云控制台安全组放行对应 **UDP 端口（默认 `34880/udp`）**。
- **安装时即指定参数**（适合自动化初始化）：
  ```sh
  curl -fsSL https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh | sudo sh -s -- --port 34880 --token "你的密钥" -y
  ```

</details>

---

### 快速上手

1. **配置中转 / 打洞节点**：打开 Windows「设置 → 中转服务器列表」，添加自建中转服务器地址与密钥（或点击同步免费 P2P 节点），并勾选挂载到「本机被控」。
2. **启动被控服务**：在 Windows 端「本机被控」点击「启动服务」（若需独立扩展屏/无显示器采集，可在设置中安装虚拟显示器驱动）。
3. **配对设备**：点击「+ 添加配对设备」，在 Android 端或另一台 Windows 端选择「+ 配对电脑」，扫码或输入配对码即可自动完成双向指纹绑定并开始连接。

---

### 仓库结构

```text
.
├── app/                          # Android 客户端源码
├── tools/
│   ├── build.ps1                 # 全平台统一构建脚本
│   ├── ci/                       # 发布清单生成脚本与测试
│   ├── deploy/                   # Linux 中转服务一键部署脚本
│   ├── installer/                # Windows Inno Setup 6 安装包脚本
│   ├── ldq-remote/               # Windows Wails 桌面控制台与前后端资源
│   ├── ldq-remote-service/       # Go 核心隧道、打洞、中继、配对、副屏与 Android JNI
│   ├── ldq-remote-streamer/      # Windows C++ 串流捕获、编码、音频与输入注入服务端
│   ├── ldq-remote-viewer/        # Windows C++ 远控窗口
│   └── p2p-probe/                # 独立 P2P / NAT 类型探测工具
├── .github/workflows/release.yml # 多端自动化构建、签名与清单发布流水线
├── versions.json                 # 各端独立版本号清单
├── THIRD_PARTY_NOTICES.md        # 第三方开源库与驱动许可声明
└── LICENSE                       # GNU GPLv3 开源协议
```

---

### 从源码构建

项目提供统一构建脚本 [tools/build.ps1](./tools/build.ps1)（构建产物位于 `dist/`），不同目标所需主要环境如下：

- **Linux Relay**（Go 1.26+）：
  ```powershell
  ./tools/build.ps1 -Target linux-amd64
  ./tools/build.ps1 -Target linux-arm64
  ```
- **Windows 客户端与被控端**（Go 1.26+、MSVC x64 / ARM64 使用 Zig C++ 工具链、Inno Setup 6、7-Zip；`amd64` 打包会自动联网校验下载 Parsec VDD）：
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
