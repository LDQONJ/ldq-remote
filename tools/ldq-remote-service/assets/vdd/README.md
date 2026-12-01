# Windows AMD64 Parsec VDD 驱动资产目录说明

本目录用于存放 `windows-amd64` 安装包所需的虚拟显示器驱动及安装器二进制（已通过 `.gitignore` 从公共 Git 仓库排除）：

- `nefconw.exe` (`1.10.0.0`, Nefarius NefCon, MIT)
- `driver/mm.dll` (`0.45.0.0`, Parsec Virtual Display Driver, 专有闭源软件)
- `driver/mm.inf`
- `driver/mm.cat`

## 自动获取方式（推荐）

直接运行构建脚本打包 `windows-amd64` 时，`tools/build.ps1` 会优先检查本地是否已有通过 SHA-256 校验的文件；若不存在，则自动从官方地址下载并解压至 `build/cache/vdd/`：

```powershell
.\tools\build.ps1 -Target windows-amd64
```

- 官方源：`https://builds.parsec.app/vdd/parsec-vdd-0.45.0.0.exe`
- 解压工具：需要 7-Zip（`7z.exe`）从官方 NSIS 安装包提取驱动文件。

## 离线 / 自定义目录覆盖

如需离线构建，可将上述 4 个文件直接放置于本目录，或通过参数/环境变量指定包含它们的目录（构建脚本会强制校验 SHA-256）：

```powershell
.\tools\build.ps1 -Target windows-amd64 -VddDir D:\path\to\vdd
# 或
$env:LDQ_VDD_DIR = "D:\path\to\vdd"
.\tools\build.ps1 -Target windows-amd64
```
