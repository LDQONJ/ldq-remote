//go:build windows && arm64

package tunnel

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed assets/vdd-arm64/MttVDD.inf assets/vdd-arm64/mttvdd.cat assets/vdd-arm64/MttVDD.dll assets/vdd-arm64/vdd_settings.xml
var embeddedArm64VddFS embed.FS

func init() {
	embeddedArm64VddExtractor = extractEmbeddedArm64VddAssets
}

func extractEmbeddedArm64VddAssets() (string, func(), error) {
	tmpDir, err := os.MkdirTemp("", "ldq-vdd-arm64-*")
	if err != nil {
		return "", nil, fmt.Errorf("创建 ARM64 虚拟屏驱动临时目录失败: %w", err)
	}
	cleanup := func() {
		_ = os.RemoveAll(tmpDir)
	}

	entries, err := fs.ReadDir(embeddedArm64VddFS, "assets/vdd-arm64")
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("读取内置 ARM64 虚拟屏驱动资源失败: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := embeddedArm64VddFS.ReadFile("assets/vdd-arm64/" + entry.Name())
		if err != nil {
			cleanup()
			return "", nil, fmt.Errorf("提取内置驱动文件 %s 失败: %w", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, entry.Name()), raw, 0644); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("写入驱动文件 %s 失败: %w", entry.Name(), err)
		}
	}
	return tmpDir, cleanup, nil
}
