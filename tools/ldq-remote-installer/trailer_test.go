package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"com.ldq/ldq-tunnel/winupdate"
)

func TestPackageRoundTripAndCorruptionDetection(t *testing.T) {
	tmp := t.TempDir()
	stubPath := filepath.Join(tmp, "stub.exe")
	stubBytes := []byte("MZ-fake-stub-binary-0123456789")
	if err := os.WriteFile(stubPath, stubBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	srcDir := filepath.Join(tmp, "src")
	vddDir := filepath.Join(srcDir, "vdd", "driver")
	if err := os.MkdirAll(vddDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(srcDir, "ldq-remote.exe")
	f2 := filepath.Join(vddDir, "mm.dll")
	if err := os.WriteFile(f1, []byte(strings.Repeat("GUI-PAYLOAD-", 1024)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("VDD-DRIVER-BYTES"), 0o644); err != nil {
		t.Fatal(err)
	}

	tarPath := filepath.Join(tmp, "payload.tar")
	entries, total, err := BuildDeterministicTar(tarPath, []PackFileInput{
		{RelPath: "ldq-remote.exe", SrcPath: f1},
		{RelPath: "vdd/driver/mm.dll", SrcPath: f2},
	})
	if err != nil {
		t.Fatalf("BuildDeterministicTar: %v", err)
	}

	zstPath := filepath.Join(tmp, "payload.tar.zst")
	if err := CompressTarZstd(tarPath, zstPath, ZstdWindowSize); err != nil {
		t.Fatalf("CompressTarZstd: %v", err)
	}
	if err := VerifyZstdStream(zstPath); err != nil {
		t.Fatalf("VerifyZstdStream: %v", err)
	}

	outExe := filepath.Join(tmp, "setup.exe")
	if err := AssembleInstallerExe(outExe, stubPath, zstPath, PackageManifest{
		AppID:      winupdate.AppID,
		AppName:    winupdate.AppDisplayName,
		Version:    "0.3.8",
		VersionTag: "v0.3.8",
		WinVer:     "0.3.8.0",
		Arch:       "amd64",
		TotalSize:  total,
		Files:      entries,
	}); err != nil {
		t.Fatalf("AssembleInstallerExe: %v", err)
	}

	pkg, err := OpenPackage(outExe)
	if err != nil {
		t.Fatalf("OpenPackage: %v", err)
	}
	if pkg.Manifest.VersionTag != "v0.3.8" || pkg.Manifest.PayloadFormat != PayloadFormatTarZstd || len(pkg.Manifest.Files) != 2 {
		t.Fatalf("unexpected manifest: %+v", pkg.Manifest)
	}

	// Stub extraction matches exact original bytes.
	extractedStub := filepath.Join(tmp, "ldq-uninstall.exe")
	if err := pkg.ExtractStubExecutable(extractedStub); err != nil {
		t.Fatalf("ExtractStubExecutable: %v", err)
	}
	gotStub, _ := os.ReadFile(extractedStub)
	if string(gotStub) != string(stubBytes) {
		t.Fatalf("extracted stub mismatch: got %q", gotStub)
	}

	// Payload extraction verifies every file and writes cleanly.
	stagingDir := filepath.Join(tmp, "staging")
	rels, err := pkg.ExtractAndVerifyPayload(stagingDir, nil)
	if err != nil {
		t.Fatalf("ExtractAndVerifyPayload: %v", err)
	}
	if len(rels) != 2 {
		t.Fatalf("expected 2 extracted files, got %v", rels)
	}
	gotVdd, _ := os.ReadFile(filepath.Join(stagingDir, "vdd", "driver", "mm.dll"))
	if string(gotVdd) != "VDD-DRIVER-BYTES" {
		t.Fatalf("unexpected vdd bytes: %q", gotVdd)
	}

	// Plain stub without trailer returns ErrNoEmbeddedPayload (uninstaller mode).
	if _, err := OpenPackage(stubPath); err != ErrNoEmbeddedPayload {
		t.Fatalf("expected ErrNoEmbeddedPayload for bare stub, got %v", err)
	}

	// Single-bit flip in payload is rejected during extraction.
	corruptExe := filepath.Join(tmp, "corrupt.exe")
	raw, _ := os.ReadFile(outExe)
	raw[len(stubBytes)+12] ^= 0xFF
	if err := os.WriteFile(corruptExe, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	corruptPkg, err := OpenPackage(corruptExe)
	if err != nil {
		t.Fatalf("OpenPackage(corrupt): %v", err)
	}
	if _, err := corruptPkg.ExtractAndVerifyPayload(filepath.Join(tmp, "corrupt-stage"), nil); err == nil {
		t.Fatalf("expected payload corruption error")
	}
}
