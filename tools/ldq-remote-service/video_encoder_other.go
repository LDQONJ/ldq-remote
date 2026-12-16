//go:build !windows

package tunnel

// QueryVideoEncoderCapabilities reports that manual host encoder selection is only exposed on Windows.
func QueryVideoEncoderCapabilities(extraDirs ...string) VideoEncoderCapabilities {
	return VideoEncoderCapabilities{
		Supported: false,
	}
}
