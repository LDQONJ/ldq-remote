//go:build windows

package tunnel

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestWindowsWebDAVDriveLabelLifecycle(t *testing.T) {
	if got := formatWindowsDriveLabel("ldq-hk-linux"); got != "LDQ远程磁盘-ldq-hk-linux" {
		t.Fatalf("unexpected label: %q", got)
	}
	if got := formatWindowsDriveLabel("  "); got != "LDQ远程磁盘" {
		t.Fatalf("unexpected blank label: %q", got)
	}
	names := windowsMountPoints2KeyNames(40888, "/ldq-abc123/LDQ远程磁盘-sg2")
	if len(names) < 2 || names[0] != `##127.0.0.1@40888#ldq-abc123#LDQ远程磁盘-sg2` || names[1] != `##127.0.0.1@40888#DavWWWRoot#ldq-abc123#LDQ远程磁盘-sg2` {
		t.Fatalf("unexpected key names: %#v", names)
	}
	if esc := escapeWebDAVURLPath("/ldq-abc123/LDQ远程磁盘-sg2"); esc != "/ldq-abc123/LDQ%E8%BF%9C%E7%A8%8B%E7%A3%81%E7%9B%98-sg2" {
		t.Fatalf("unexpected escaped prefix: %q", esc)
	}

	keyPaths, err := setWindowsWebDAVDriveLabel(65431, "/ldq-unit-test-label/LDQ远程磁盘-单元测试", "LDQ远程磁盘-单元测试")
	if err != nil {
		t.Fatalf("setWindowsWebDAVDriveLabel: %v", err)
	}
	defer removeWindowsWebDAVDriveLabels(keyPaths)

	for _, kp := range keyPaths {
		k, err := registry.OpenKey(registry.CURRENT_USER, kp, registry.QUERY_VALUE)
		if err != nil {
			t.Fatalf("OpenKey(%s): %v", kp, err)
		}
		val, _, err := k.GetStringValue("_LabelFromReg")
		_ = k.Close()
		if err != nil || val != "LDQ远程磁盘-单元测试" {
			t.Fatalf("unexpected _LabelFromReg on %s: %q err=%v", kp, val, err)
		}
	}

	removeWindowsWebDAVDriveLabels(keyPaths)
	for _, kp := range keyPaths {
		if k2, err := registry.OpenKey(registry.CURRENT_USER, kp, registry.QUERY_VALUE); err == nil {
			_ = k2.Close()
			t.Fatalf("expected key %q to be deleted", kp)
		}
	}
}

func TestParseStaleLDQWebDAVPort(t *testing.T) {
	if port, ok := parseStaleLDQWebDAVPort(`Remote name       \\127.0.0.1@40888\DavWWWRoot\ldq-4240e1f4d396`); !ok || port != 40888 {
		t.Fatalf("expected port 40888, got (%d, %v)", port, ok)
	}
	if _, ok := parseStaleLDQWebDAVPort(`Remote name       \\nas.local\share`); ok {
		t.Fatalf("must not match non-LDQ network share")
	}
}
