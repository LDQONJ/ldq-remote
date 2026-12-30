package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	installer "com.ldq/ldq-installer"
	"com.ldq/ldq-tunnel/winupdate"
)

func main() {
	stubPath := flag.String("stub", "", "编译好的 ldq-setup.exe stub 路径")
	cablePath := flag.String("vbcable", "", "VB-CABLE 官方原始 ZIP 路径")
	stageDir := flag.String("stage", "", "Windows 产物暂存目录 (如 build/stage/windows-amd64)")
	repoRoot := flag.String("repo-root", ".", "仓库根目录 (读取 LICENSE/THIRD_PARTY_NOTICES.md)")
	version := flag.String("version", "0.1.0", "语义化版本号 (不含 v 前缀)")
	tag := flag.String("tag", "v0.1.0", "版本标签 (含 v 前缀)")
	winVer := flag.String("winver", "0.1.0.0", "Windows PE 版本号")
	arch := flag.String("arch", "amd64", "目标架构 (amd64 | arm64)")
	outPath := flag.String("out", "", "输出安装程序路径")
	_ = flag.String("sevenzip", "", "已废弃（安装包已切换为内置纯 Go ZSTD 压缩）")
	flag.Parse()

	if *stubPath == "" || *stageDir == "" || *outPath == "" || *cablePath == "" {
		log.Fatalf("用法: ldq-pack -vbcable <driver.zip> -stub <stub.exe> -stage <stageDir> -repo-root <repo> -version <ver> -tag <tag> -winver <wver> -arch <amd64|arm64> -out <setup.exe> [-sevenzip <7z.exe>]")
	}

	inputs := []installer.PackFileInput{
		{RelPath: installer.VBCableArchive, SrcPath: *cablePath},
		{RelPath: "LICENSE", SrcPath: filepath.Join(*repoRoot, "LICENSE")},
		{RelPath: "THIRD_PARTY_NOTICES.md", SrcPath: filepath.Join(*repoRoot, "THIRD_PARTY_NOTICES.md")},
		{RelPath: winupdate.DesktopExeName, SrcPath: filepath.Join(*stageDir, winupdate.DesktopExeName)},
		{RelPath: winupdate.ServiceExeName, SrcPath: filepath.Join(*stageDir, winupdate.ServiceExeName)},
		{RelPath: winupdate.TermHostExeName, SrcPath: filepath.Join(*stageDir, winupdate.TermHostExeName)},
		{RelPath: winupdate.TermViewerExeName, SrcPath: filepath.Join(*stageDir, winupdate.TermViewerExeName)},
		{RelPath: winupdate.StreamerExeName, SrcPath: filepath.Join(*stageDir, winupdate.StreamerExeName)},
		{RelPath: winupdate.VddKeeperExeName, SrcPath: filepath.Join(*stageDir, winupdate.VddKeeperExeName)},
		{RelPath: winupdate.ViewerExeName, SrcPath: filepath.Join(*stageDir, winupdate.ViewerExeName)},
		{RelPath: "ldq.cmd", SrcPath: filepath.Join(*stageDir, "ldq.cmd")},
	}

	if strings.EqualFold(*arch, "amd64") {
		vddRoot := filepath.Join(*stageDir, "vdd")
		vddFiles, err := winupdate.CollectRegularFiles(vddRoot)
		if err != nil {
			log.Fatalf("扫描 vdd 目录失败 (%s): %v", vddRoot, err)
		}
		if len(vddFiles) == 0 {
			log.Fatalf("amd64 安装包缺少 vdd 驱动文件: %s", vddRoot)
		}
		for _, rel := range vddFiles {
			inputs = append(inputs, installer.PackFileInput{
				RelPath: filepath.ToSlash(filepath.Join("vdd", rel)),
				SrcPath: filepath.Join(vddRoot, rel),
			})
		}
	}

	tmpDir, err := os.MkdirTemp("", "ldq-pack-*")
	if err != nil {
		log.Fatalf("创建临时目录失败: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	tarPath := filepath.Join(tmpDir, "payload.tar")
	entries, totalSize, err := installer.BuildDeterministicTar(tarPath, inputs)
	if err != nil {
		log.Fatalf("生成 TAR 载荷失败: %v", err)
	}

	zstPath := filepath.Join(tmpDir, "payload.tar.zst")
	if err := installer.CompressTarZstd(tarPath, zstPath, installer.ZstdWindowSize); err != nil {
		log.Fatalf("ZSTD 压缩失败: %v", err)
	}

	if err := installer.VerifyZstdStream(zstPath); err != nil {
		log.Fatalf("验证 ZSTD 载荷失败: %v", err)
	}

	manifest := installer.PackageManifest{
		AppID:      winupdate.AppID,
		AppName:    winupdate.AppDisplayName,
		Version:    *version,
		VersionTag: *tag,
		WinVer:     *winVer,
		Arch:       *arch,
		TotalSize:  totalSize,
		Files:      entries,
	}
	if err := installer.AssembleInstallerExe(*outPath, *stubPath, zstPath, manifest); err != nil {
		log.Fatalf("组装安装包失败: %v", err)
	}

	stOut, _ := os.Stat(*outPath)
	stZst, _ := os.Stat(zstPath)
	stStub, _ := os.Stat(*stubPath)
	fmt.Printf("Packed %s (zstd-best-32m): stub=%d payload=%d (raw=%d, %d files) total=%d\n",
		*outPath, stStub.Size(), stZst.Size(), totalSize, len(entries), stOut.Size())
}
