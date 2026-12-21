package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	installer "com.ldq/ldq-installer"
	"com.ldq/ldq-tunnel/winupdate"
)

func main() {
	stubPath := flag.String("stub", "", "编译好的 ldq-setup.exe stub 路径")
	stageDir := flag.String("stage", "", "Windows 产物暂存目录 (如 build/stage/windows-amd64)")
	repoRoot := flag.String("repo-root", ".", "仓库根目录 (读取 LICENSE/THIRD_PARTY_NOTICES.md)")
	version := flag.String("version", "0.1.0", "语义化版本号 (不含 v 前缀)")
	tag := flag.String("tag", "v0.1.0", "版本标签 (含 v 前缀)")
	winVer := flag.String("winver", "0.1.0.0", "Windows PE 版本号")
	arch := flag.String("arch", "amd64", "目标架构 (amd64 | arm64)")
	outPath := flag.String("out", "", "输出安装程序路径")
	sevenZip := flag.String("sevenzip", "", "可选 7z.exe 路径（用于高速多线程 LZMA2 压缩）")
	flag.Parse()

	if *stubPath == "" || *stageDir == "" || *outPath == "" {
		log.Fatalf("用法: ldq-pack -stub <stub.exe> -stage <stageDir> -repo-root <repo> -version <ver> -tag <tag> -winver <wver> -arch <amd64|arm64> -out <setup.exe> [-sevenzip <7z.exe>]")
	}

	inputs := []installer.PackFileInput{
		{RelPath: "LICENSE", SrcPath: filepath.Join(*repoRoot, "LICENSE")},
		{RelPath: "THIRD_PARTY_NOTICES.md", SrcPath: filepath.Join(*repoRoot, "THIRD_PARTY_NOTICES.md")},
		{RelPath: winupdate.DesktopExeName, SrcPath: filepath.Join(*stageDir, winupdate.DesktopExeName)},
		{RelPath: winupdate.ServiceExeName, SrcPath: filepath.Join(*stageDir, winupdate.ServiceExeName)},
		{RelPath: winupdate.TermHostExeName, SrcPath: filepath.Join(*stageDir, winupdate.TermHostExeName)},
		{RelPath: winupdate.TermViewerExeName, SrcPath: filepath.Join(*stageDir, winupdate.TermViewerExeName)},
		{RelPath: winupdate.StreamerExeName, SrcPath: filepath.Join(*stageDir, winupdate.StreamerExeName)},
		{RelPath: winupdate.ViewerExeName, SrcPath: filepath.Join(*stageDir, winupdate.ViewerExeName)},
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

	xzPath := filepath.Join(tmpDir, "payload.tar.xz")
	used7z := false
	if sz := strings.TrimSpace(*sevenZip); sz != "" {
		if st, sErr := os.Stat(sz); sErr == nil && !st.IsDir() {
			cmd := exec.Command(sz, "a", "-txz", "-mx=9", "-m0=lzma2", "-md=64m", "-mf=off", "-mmt=on", "-y", xzPath, tarPath)
			out, cErr := cmd.CombinedOutput()
			if cErr != nil {
				log.Printf("7z LZMA2 压缩失败，回退纯 Go XZ 压缩: %v (%s)", cErr, strings.TrimSpace(string(out)))
				_ = os.Remove(xzPath)
			} else {
				used7z = true
			}
		}
	}
	if !used7z {
		if err := installer.CompressTarXZPureGo(tarPath, xzPath); err != nil {
			log.Fatalf("纯 Go LZMA2/XZ 压缩失败: %v", err)
		}
	}

	if err := installer.VerifyXZStream(xzPath); err != nil {
		log.Fatalf("验证 LZMA2/XZ 载荷失败: %v", err)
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
	if err := installer.AssembleInstallerExe(*outPath, *stubPath, xzPath, manifest); err != nil {
		log.Fatalf("组装安装包失败: %v", err)
	}

	stOut, _ := os.Stat(*outPath)
	stXZ, _ := os.Stat(xzPath)
	stStub, _ := os.Stat(*stubPath)
	comp := "pure-go-xz"
	if used7z {
		comp = "7z-lzma2-64m"
	}
	fmt.Printf("Packed %s (%s): stub=%d payload=%d (raw=%d, %d files) total=%d\n",
		*outPath, comp, stStub.Size(), stXZ.Size(), totalSize, len(entries), stOut.Size())
}
