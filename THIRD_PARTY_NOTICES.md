# 第三方组件与版权声明 (Third-Party Notices)

本仓库中由项目作者编写的自研源代码依据 **GNU General Public License v3.0 (GPLv3)** 许可发布（详见根目录 [`LICENSE`](./LICENSE)）。

本项目编译、集成或随安装包分发的以下第三方库、驱动及二进制组件各自保留其原作者版权与原许可协议，**不因随本软件一同打包而改变其原有授权性质**：

---

## 1. 第三方开源库

| 组件 | 观测版本 | 许可协议 | 用途说明 |
| --- | --- | --- | --- |
| **FreeRDP** (`libfreerdp3.so`, `libfreerdp-client3.so`, `libfreerdp-android.so`, `libwinpr3.so`) | `3.33.2` | Apache-2.0 | Android 端 RDP 客户端协议与 JNI 桥接支持 |
| **FFmpeg** (`libavcodec.so`, `libavformat.so`, `libavfilter.so`, `libavdevice.so`, `libavutil.so`, `libswresample.so`, `libswscale.so`) | `7.1.4` | LGPL-2.1-or-later | Android 端音视频解码与处理组件（构建参数 `--enable-libopenh264 --enable-libopus`，未启用 GPL 组件） |
| **OpenSSL** (`libcrypto.so`, `libssl.so`) | `4.0.1` | Apache-2.0 | Android 原生加密与 TLS 支持库 |
| **OpenH264** (`libopenh264.so`) | — | BSD-2-Clause | 视频编码/解码支持库（随 Android 原生库携带） |
| **Opus** (`libopus.so`, `tools/third_party/opus`) | `1.5.2` | BSD-3-Clause | 音频与麦克风重定向 Opus 编解码库（Windows / macOS / Linux 静态链接及 Android 原生库） |
| **libwebp / libpng / libjpeg-turbo / cJSON / uriparser / libc++_shared** | — | BSD / MIT / Zlib 等各自原协议 | FreeRDP Android 原生依赖库 |
| **parsec-vdd.h** ([third_party/parsec-vdd.h](./tools/ldq-remote-streamer/third_party/parsec-vdd.h)) | — | BSD-2-Clause | Windows 虚拟显示器驱动通信头文件（Copyright © 2023 Nguyen Duy） |
| **Wails** (`github.com/wailsapp/wails/v2`) | `v2.17.1` | MIT | Windows 桌面控制台框架 |
| **quic-go** (`github.com/quic-go/quic-go`) | `v0.65.0` | MIT | P2P / 中继 QUIC 传输与加密隧道底层 |
| **go-qrcode** (`github.com/skip2/go-qrcode`) | — | MIT | 桌面端配对二维码生成 |
| **golang.org/x/{crypto,sys,net,text}** | — | BSD-3-Clause | Go 标准扩展密码学与系统调用库 |
| **charm.land/cvt** (`ultraviolet`, `x/ansi`, `colorprofile`, `go-runewidth`, `uniseg`) | `v1.0.1` | Apache-2.0 / MIT | Windows 常驻终端守护进程 (`ldq-term-host.exe`) 虚拟终端屏幕缓冲与多端适配渲染内核 |
| **libvterm** (`tools/ldq-term-viewer/third_party/libvterm`, `tools/ldq-remote-streamer-macos/Sources/CLdqTermCore/vterm`) | `0.3.3` | MIT | Windows / macOS 原生终端窗口 (`ldq-term-viewer`) VT 解析与终端状态机（Copyright © 2008 Paul Evans） |
| **JetBrains Mono** (`tools/ldq-term-viewer/fonts`, `tools/ldq-remote-streamer-macos/Sources/ldq-term-viewer/Resources/fonts`, `app/src/main/assets/fonts`) | `Core 4` (Regular/Bold/Italic/BoldItalic) | SIL OFL-1.1 | 三端远程终端内置默认等宽英文字体（含 `OFL.txt`，Copyright 2020 The JetBrains Mono Project Authors） |
| **AndroidX / Jetpack Compose / Kotlin / ZXing** (`com.google.zxing:core`) | `3.5.3` | Apache-2.0 | Android 界面框架与二维码解析 |
| **Termux Terminal Libraries** (`terminal-emulator`, `terminal-view`) | `0.118.0` (裁剪/定制版) | Apache-2.0 | Android 端原生 Canvas 终端仿真引擎与渲染视图 |
| **librime** (`librime_jni.so`) | `1.18.0` | BSD-3-Clause | Android 端内置 Rime 拼音输入引擎（无 Lua 插件） |
| **yaml-cpp / leveldb / marisa-trie / OpenCC / Boost** | — | MIT / BSD / Apache-2.0 / BSL-1.0 | `librime` 静态依赖库（未分发 OpenCC 繁简词典数据） |
| **雾凇拼音（rime-ice）** (`assets/rime/rime_data.zip`) | — | GPL-3.0 | Android 端简体拼音词库与无 Lua 输入方案（`8105`/`base`/`ext`/`tencent`/`others` + `melt_eng`，已移除 Lua/OpenCC/Emoji/拆字反查及大字表 `41448`） |

---

## 2. 第三方驱动及命令行工具资产

下列组件受各自厂商或开源作者独立许可约束：

1. **Parsec Virtual Display Driver**（`driver/mm.dll`, `driver/mm.inf`, `driver/mm.cat`，版本 `0.45.0.0`）
   - 版权归属：`Parsec Cloud, Inc.`
   - 获取方式：因许可性质为**专有闭源软件**，已从本项目公共 Git 源码仓库移除。使用 `tools/build.ps1` 构建 `windows-amd64` 安装包时，脚本会自动从 Parsec 官方下载地址（`https://builds.parsec.app/vdd/parsec-vdd-0.45.0.0.exe`）联网获取并执行严格 SHA-256 校验（亦支持通过 `-VddDir` / `LDQ_VDD_DIR` 指定离线目录）。
   - 说明：**该驱动二进制不受本项目 GPLv3 协议授权**。若公开或商业再分发已包含该驱动的 `windows-amd64` 成品安装包，请注意遵守 Parsec 官方使用与分发条款；仓库源码作者不拥有且不授予该闭源二进制的额外再分发许可。
2. **nefcon**（`nefconw.exe`，版本 `1.10.0.0`）
   - 版权归属：`Copyright (C) 2022-2023 Nefarius Software Solutions e.U.`
   - 获取方式：随 Parsec 官方安装包一并在构建 `windows-amd64` 时在线提取并做 SHA-256 校验，未直接检入公共 Git 仓库。
   - 许可协议：MIT License（上游项目 `nefarius/nefcon`）。
3. **MttVDD**（`tools/ldq-remote-service/assets/vdd-arm64/MttVDD.dll`, `MttVDD.inf`, `mttvdd.cat`, `vdd_settings.xml`，驱动日期版本 `10/16/2024,23.36.44.587`）
   - 来源：MikeTheTech / 社区开源 Virtual Display Driver（Windows ARM64 适配版）
   - 说明：遵循其上游开源许可协议（不含微软 WHQL 徽标签名）。

4. **VB-CABLE**（标准版，Windows 安装程序，Copyright Vincent Burel）
   - 来源：[www.vb-cable.com](https://www.vb-cable.com/)。VB-CABLE 是捐赠软件（Donationware），欢迎[捐赠或购买许可](https://vb-audio.com/Services/licensing.htm)。
   - Windows 安装版附带原封不动的官方驱动包，检测到已有驱动时跳过安装。虚拟音频设备供串流麦克风使用。卸载 LDQ 时保留该共享驱动。
   - 本组件不受 GPLv3 授权。专业使用和分发须遵守 [VB-Audio 许可说明](https://vb-audio.com/Services/licensing.htm)，尤其是组织内的授权要求。

---

## 3. 二进制分发与对应源码说明

根据 GNU GPLv3 第 6 条规定，本项目的 Windows 安装包在安装目录中随附本文件与 [`LICENSE`](./LICENSE)。通过本软件仓库构建分发的自研组件均遵循 GPLv3 开源，对应完整源代码均托管于本项目源代码仓库中。

### github.com/go-ole/go-ole v1.3.0（Windows 安装程序）

The MIT License (MIT)

Copyright © 2013-2017 Yasuhiro Matsumoto, <mattn.jp@gmail.com>

Permission is hereby granted, free of charge, to any person obtaining a copy of
this software and associated documentation files (the “Software”), to deal in
the Software without restriction, including without limitation the rights to
use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies
of the Software, and to permit persons to whom the Software is furnished to do
so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED “AS IS”, WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

### github.com/moutend/go-wca v0.3.0（Windows 安装程序）

MIT License

Copyright (c) 2020 Yoshiyuki Koyanagi <moutend@gmail.com>

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
