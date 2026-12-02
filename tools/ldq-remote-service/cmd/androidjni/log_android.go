//go:build android && cgo

package main

/*
#cgo LDFLAGS: -llog
#include <android/log.h>
#include <stdlib.h>

static void ldq_android_log(const char* tag, const char* msg) {
	__android_log_write(ANDROID_LOG_INFO, tag, msg);
}
*/
import "C"
import (
	"log"
	"strings"
	"sync"
	"unsafe"
)

type androidLogWriter struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (w *androidLogWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		s := w.buf.String()
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(s[:idx], "\r")
		rest := s[idx+1:]
		w.buf.Reset()
		w.buf.WriteString(rest)
		if line != "" {
			emitAndroidLogLine(line)
		}
	}
	return len(p), nil
}

var androidLogTag = C.CString("ldq-tunnel")

func emitAndroidLogLine(line string) {
	clean := strings.ReplaceAll(line, "\x00", " ")
	cMsg := C.CString(clean)
	if cMsg != nil {
		C.ldq_android_log(androidLogTag, cMsg)
		C.free(unsafe.Pointer(cMsg))
	}
}

func init() {
	log.SetOutput(&androidLogWriter{})
}
