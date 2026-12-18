package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseAndNormalizeDockOpenPaths(t *testing.T) {
	if got := parseDockOpenFilePayload("   \r\n \n"); len(got) != 0 {
		t.Fatalf("expected empty slice for blank payload, got %#v", got)
	}

	raw := "/tmp/a/../photo.png\r\n\n  \n/tmp/photo.png\n/tmp/doc with space.pdf\n"
	got := parseDockOpenFilePayload(raw)
	want := []string{
		filepath.Clean("/tmp/a/../photo.png"),
		filepath.Clean("/tmp/doc with space.pdf"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseDockOpenFilePayload() = %#v, want %#v", got, want)
	}
}

func TestAppPendingDockOpenFilesLifecycle(t *testing.T) {
	app := NewApp()

	app.onTrayOpenFiles([]string{"   ", ""})
	if got := app.ConsumePendingDockOpenFiles(); got != nil {
		t.Fatalf("expected nil after blank paths, got %#v", got)
	}

	app.onTrayOpenFiles([]string{"/Users/demo/Desktop/a.txt", "/Users/demo/Desktop/a.txt", "/Users/demo/Desktop/b.png"})
	got := app.ConsumePendingDockOpenFiles()
	want := []string{
		filepath.Clean("/Users/demo/Desktop/a.txt"),
		filepath.Clean("/Users/demo/Desktop/b.png"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ConsumePendingDockOpenFiles() = %#v, want %#v", got, want)
	}
	if again := app.ConsumePendingDockOpenFiles(); again != nil {
		t.Fatalf("expected second ConsumePendingDockOpenFiles() to be nil, got %#v", again)
	}

	app.onTrayOpenFiles([]string{"/Users/demo/Desktop/c.zip"})
	app.ClearPendingDockOpenFiles()
	if cleared := app.ConsumePendingDockOpenFiles(); cleared != nil {
		t.Fatalf("expected nil after ClearPendingDockOpenFiles(), got %#v", cleared)
	}
}
