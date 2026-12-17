//go:build darwin && cgo

package main

import "testing"

func TestDarwinPasteboardNonFileURLGuard(t *testing.T) {
	if testPasteboardHasNonFileURL("") {
		t.Fatalf("empty pasteboard must not be treated as non-file URL")
	}
	if testPasteboardHasNonFileURL("file:///tmp/ldq-test.txt") {
		t.Fatalf("file:// URL must be allowed for OS file drop")
	}
	if !testPasteboardHasNonFileURL("data:image/jpeg;base64,/9j/4AAQ") {
		t.Fatalf("data: image URL must be blocked before Wails calls fileSystemRepresentation")
	}
	if !testPasteboardHasNonFileURL("https://github.com/LDQONJ/ldq-remote") {
		t.Fatalf("https:// URL must be blocked before Wails calls fileSystemRepresentation")
	}
}
