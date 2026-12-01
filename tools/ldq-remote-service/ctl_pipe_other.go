//go:build !windows

package tunnel

import (
	"context"
	"fmt"
)

func StartControlPipeServer(_ context.Context, _ string, _ ControlPipeHandler) (func(), error) {
	return func() {}, fmt.Errorf("Windows 命名管道控制服务仅支持在 Windows 平台运行")
}

func StartAdminControlPipeServer(_ context.Context, _ string, _ ControlPipeHandler) (func(), error) {
	return func() {}, fmt.Errorf("Windows 命名管道控制服务仅支持在 Windows 平台运行")
}

func StartStatusPipeServer(_ context.Context, _ string, _ ControlPipeHandler) (func(), error) {
	return func() {}, fmt.Errorf("Windows 命名管道控制服务仅支持在 Windows 平台运行")
}

func StartControlPipeServerWithSDDL(_ context.Context, _, _ string, _ ControlPipeHandler) (func(), error) {
	return func() {}, fmt.Errorf("Windows 命名管道控制服务仅支持在 Windows 平台运行")
}

func CallControlPipe(_ context.Context, _ string, _ PipeRequest) (PipeResponse, error) {
	return PipeResponse{}, fmt.Errorf("Windows 命名管道客户端仅支持在 Windows 平台调用")
}
