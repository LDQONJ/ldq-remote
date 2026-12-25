# Linux 无头桌面环境部署指南

`setup-headless-gnome.sh` 用于在没有物理显示器的 Ubuntu / Debian 服务器上配置开箱即用的无头 GNOME + `fcitx5` 会话与 `ldq-remote` 开机自启服务：

- **默认模式（`--mode wayland`，推荐）**：使用 GNOME Shell / Mutter 原生无头 Wayland 合成器（`--headless --virtual-monitor`），开启 `scale-monitor-framebuffer` 原生小数缩放（125% / 150% / 175% / 200% 统一清晰缩放，对齐 Windows / macOS），并通过 PipeWire + Mutter `ScreenCast` / `RemoteDesktop` D-Bus 提供低延迟抓屏、独立光标、动态虚拟屏分辨率、键鼠注入与原生剪贴板同步。
- **兼容模式（`--mode x11`）**：在独立虚拟 Xorg（`xserver-xorg-video-dummy`，默认 `:20.0`）上运行 GNOME，不干扰已有 `:0` 或 `:10`/`:11` XRDP 会话。

## 1. 快速部署

解压发行包 `ldq-remote-v<ver>-linux-amd64-portable.tar.gz` 到 `/opt/ldq-remote` 后执行：

```bash
# 原生 Wayland 无头桌面（默认，推荐）
sudo bash /opt/ldq-remote/deploy/setup-headless-gnome.sh \
  --user <桌面用户名> \
  --bin-dir /opt/ldq-remote

# 如需旧版 X11 虚拟屏模式
sudo bash /opt/ldq-remote/deploy/setup-headless-gnome.sh \
  --mode x11 \
  --user <桌面用户名> \
  --display 20 \
  --bin-dir /opt/ldq-remote
```

可选参数：
- `--mode wayland|x11`：选择无头会话模式（默认 `wayland`）。
- `--virtual-monitor <WxH@R>`：Wayland 模式初始虚拟屏参数（默认 `1920x1080@60`；串流连接时会按客户端需求动态切换分辨率与缩放）。
- `--display <N>`：仅 `x11` 模式生效，指定虚拟 Xorg 显示号（默认 `20`）。
- `--dry-run`：仅预览写入的文件和命令，不做修改。
- `--no-fcitx5`：跳过安装/配置 `fcitx5` 中文输入法。
- `--no-gui`：不生成 `ldq-remote-gui.service`。
- `--skip-apt`：跳过 `apt-get` 依赖安装。

## 2. 常见注意点

- **原生 Wayland 缩放与分辨率**：`ldq-remote-streamer` 会自动检测 Mutter Wayland，按客户端请求的缩放比例自动对齐虚拟屏分辨率，通过 `org.gnome.Mutter.DisplayConfig.ApplyMonitorsConfig` 应用真实小数缩放（不再依赖 `text-scaling-factor` 临时放大）；若环境非 Wayland，会自动回退到 X11 后端。
- **无 GPU 服务器软件渲染**：无 `/dev/dri/renderD128` 时脚本自动设置 `LIBGL_ALWAYS_SOFTWARE=1` 与 `WEBKIT_DISABLE_DMABUF_RENDERER=1`；有物理 GPU 时自动走硬件加速。
- **开机自启**：脚本会自动执行 `loginctl enable-linger <user>` 并启用用户级 `systemd` 服务，确保重启后无需本地登录即可自动拉起桌面与远控服务。
- **旧版 X11 模式注意点**：不要在 `xorg-ldq-dummy.conf` 中给 `DUMMY0` 添加重复的 `PreferredMode`，否则 Ubuntu 24.04 的 `mutter 46` 会触发 `crtc_mode != output_info->preferred_mode` 断言崩溃。
- **中文输入法**：Wayland 模式默认使用 GNOME 原生 `zwp_text_input_v3` + `ibus-libpinyin`（不强制 `GTK_IM_MODULE=fcitx`，Snap Firefox / GTK3 / GTK4 / Qt / 终端全原生兼容且无 AppArmor 拦截，`Ctrl+Space` 或 `Super+Space` 切换）；旧版 `--mode x11` 仍沿用 `fcitx5`。
- **远程终端**：将 `ldq-term-host` 与 `ldq-remote-service` 放在同一目录（如 `/opt/ldq-remote/`），Windows / Android / Linux 控制端即可直开托管终端（无 CGO 依赖）。
