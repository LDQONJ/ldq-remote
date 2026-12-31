//go:build !windows && !darwin && !linux

package main

func platformReadClipboardFilesOrImage() (ClipboardPasteResult, error) {
	return ClipboardPasteResult{}, nil
}
