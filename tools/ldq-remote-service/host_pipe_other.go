//go:build !windows

package tunnel

import "context"

func (h *HostService) startInternalPipeServer(_ context.Context) (func(), error) {
	return func() {}, nil
}
