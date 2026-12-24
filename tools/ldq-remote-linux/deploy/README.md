# Linux 无头桌面环境部署指南

`setup-headless-gnome.sh` 用于在没有物理显示器的 Ubuntu / Debian 服务器上创建独立的虚拟 Xorg（`xserver-xorg-video-dummy`）+ GNOME + `fcitx5` 会话，默认运行在 `:20.0`，不干扰本机 `:0` 或已有的 `:10` / `:11` XRDP 会话。

## 1. 快速部署

解压发行包 `ldq-remote-v<ver>-linux-amd64-portable.tar.gz` 到 `/opt/ldq-remote` 后执行：

```bash
sudo bash /opt/ldq-remote/deploy/setup-headless-gnome.sh \
  --user <桌面用户名> \
  --display 20 \
  --bin-dir /opt/ldq-remote
```

可选参数：
- `--dry-run`：仅预览写入的文件和命令，不做修改。
- `--no-fcitx5`：跳过安装/配置 `fcitx5` 中文输入法。
- `--no-gui`：不生成 `ldq-remote-gui.service`。
- `--skip-apt`：跳过 `apt-get` 依赖安装。

## 2. 常见注意点

- **不要在 `xorg-ldq-dummy.conf` 中给 `DUMMY0` 添加重复的 `PreferredMode`**：Ubuntu 24.04 的 `mutter 46` 会触发 `crtc_mode != output_info->preferred_mode` 断言崩溃。脚本已通过 `ldq-post-dummy-x11.sh` 动态添加 `4K/2.5K/2K` 模式。
- **使用原生用户 D-Bus（`/run/user/<uid>/bus`）**：这样 `org.gnome.Shell@x11.service` 会运行在 `user-<uid>.slice` 内，Snap 应用（如 Firefox）可正常启动。
- **Snap Firefox 中文输入**：因 Snap AppArmor 默认禁止直连 `org.fcitx.Fcitx.InputMethod1`，如 Firefox 内只能输入英文，可在 `~/.local/share/applications/firefox_firefox.desktop` 覆盖 `Exec=`，前置 `env GTK_IM_MODULE=xim XMODIFIERS=@im=fcitx`。
- **fcitx5 快捷键冲突**：脚本已将 `fcitx5` 默认输入法配置精简为 `keyboard-us` + `pinyin` 并解除 GNOME 默认 `<Control>space` 冲突；手动修改 `~/.config/fcitx5/profile` 前请先停止 `fcitx5`。
- **远程终端**：将 `ldq-term-host` 与 `ldq-remote-service` 放在同一目录（如 `/opt/ldq-remote/`），Windows / Android / Linux 控制端即可直开托管终端（无 CGO 依赖）。
