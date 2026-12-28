//go:build android

package tunnel

import (
	"context"
	"errors"
	"io"
)

func DesktopCLIBridgeAddr() string  { return "" }
func HeadlessCLIBridgeAddr() string { return "" }

func StartDesktopCLIBridgeServer(_ context.Context, _ func(DesktopCLIBridgeRequest, io.ReadWriteCloser)) (func(), error) {
	return func() {}, errors.New("not supported on android")
}

func StartDesktopCLIBridgeServerAt(_ context.Context, _ string, _ func(DesktopCLIBridgeRequest, io.ReadWriteCloser)) (func(), error) {
	return func() {}, errors.New("not supported on android")
}

func DialDesktopCLIBridge(_ context.Context) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported on android")
}

func DialDesktopCLIBridgeAt(_ context.Context, _ string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported on android")
}
