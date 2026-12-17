package tunnel

import (
	"testing"
)

func TestNormalizeVideoEncoder(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"  AUTO ", ""},
		{"hw", ""},
		{"hardware", ""},
		{"GPU", ""},
		{"CPU", "cpu"},
		{" sw ", "cpu"},
		{"Software", "cpu"},
		{"nvidia", "gpu:nvidia"},
		{"NVENC", "gpu:nvidia"},
		{"gpu:nvidia", "gpu:nvidia"},
		{"intel", "gpu:intel"},
		{"QSV", "gpu:intel"},
		{"quicksync", "gpu:intel"},
		{"gpu:intel", "gpu:intel"},
		{"amd", "gpu:amd"},
		{"amf", "gpu:amd"},
		{"Radeon", "gpu:amd"},
		{"qualcomm", "gpu:qualcomm"},
		{"adreno", "gpu:qualcomm"},
		{"gpu:ven_1234", "gpu:ven_1234"},
		{"gpu:bad value", ""},
		{"gpu:too_long_identifier_for_vendor_field_12345", ""},
		{"unknown", ""},
	}
	for _, tc := range cases {
		if got := NormalizeVideoEncoder(tc.in); got != tc.want {
			t.Fatalf("NormalizeVideoEncoder(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeVideoCaptureMode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"dxgi", ""},
		{" AUTO ", ""},
		{"gdi", "gdi"},
		{" GDI_OFFLOAD ", "gdi"},
		{"offload", "gdi"},
		{"independent", "gdi"},
		{"unknown", ""},
	}
	for _, tc := range cases {
		if got := NormalizeVideoCaptureMode(tc.in); got != tc.want {
			t.Fatalf("NormalizeVideoCaptureMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseVideoEncoderProbeJSON(t *testing.T) {
	raw := []byte("[diag] noise\n{\"cpuAvailable\":true,\"hardwareEncoders\":[{\"id\":\"gpu:nvidia\",\"vendor\":\"nvidia\",\"adapterName\":\"NVIDIA GeForce GTX 1070\",\"encoderName\":\"NVIDIA HEVC Encoder MFT\",\"supportsHevc\":true,\"supportsH264\":true},{\"id\":\"NVIDIA\",\"vendor\":\"nvidia\",\"adapterName\":\"dup\"},{\"id\":\"\",\"vendor\":\"intel\",\"adapterName\":\"Intel(R) HD Graphics 630\",\"encoderName\":\"Intel(R) Quick Sync Video H.264 Encoder MFT\",\"supportsHevc\":true,\"supportsH264\":true}]}\n")
	caps, err := parseVideoEncoderProbeJSON(raw)
	if err != nil {
		t.Fatalf("parseVideoEncoderProbeJSON error: %v", err)
	}
	if !caps.Supported || !caps.Detected || !caps.CPUAvailable {
		t.Fatalf("unexpected capability flags: %+v", caps)
	}
	if len(caps.HardwareEncoders) != 2 {
		t.Fatalf("expected 2 deduplicated hardware encoders, got %d (%+v)", len(caps.HardwareEncoders), caps.HardwareEncoders)
	}
	if caps.HardwareEncoders[0].ID != "gpu:nvidia" || caps.HardwareEncoders[1].ID != "gpu:intel" {
		t.Fatalf("unexpected hardware encoder IDs: %+v", caps.HardwareEncoders)
	}
}
