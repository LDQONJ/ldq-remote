//go:build !linux || android

package tunnel

import (
	"os"
	"path/filepath"
)

type unixDesktopDirs struct {
	desktop   string
	downloads string
	documents string
	pictures  string
}

func resolveLinuxDesktopUserHomeDir() string {
	return ""
}

func resolveUnixDesktopDirs(primary string) unixDesktopDirs {
	pick := func(sub string) string {
		p := filepath.Join(primary, sub)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
		return ""
	}
	return unixDesktopDirs{
		desktop:   pick("Desktop"),
		downloads: pick("Downloads"),
		documents: pick("Documents"),
		pictures:  pick("Pictures"),
	}
}

func mkdirAllForLocalWrite(dir string, perm os.FileMode) error {
	return os.MkdirAll(dir, perm)
}

func chownFileFromParent(_ *os.File, _ string) {}
