//go:build windows || darwin || linux

package main

import (
	"bytes"
	"testing"
)

func TestVTQueryStripperStripsQueriesAndPreservesNormalVT(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "CPR_and_DSR",
			in:   "root# \x1b[6n\x1b[?6n\x1b[5n\x1b[?5nok",
			want: "root# ok",
		},
		{
			name: "DA1_DA2_DA3_XTVERSION_KittyQuery",
			in:   "A\x1b[c\x1b[0c\x1b[>c\x1b[>0c\x1b[=c\x1b[>q\x1b[>0q\x1b[?uB",
			want: "AB",
		},
		{
			name: "DECRQM_private_and_ansi",
			in:   "X\x1b[?2026$p\x1b[?2004$p\x1b[4$pY",
			want: "XY",
		},
		{
			name: "XTWINOPS_query_stripped_title_stack_preserved",
			in:   "\x1b[22;0;0t\x1b[14t\x1b[18t\x1b[21t\x1b[23;0;0t",
			want: "\x1b[22;0;0t\x1b[23;0;0t",
		},
		{
			name: "OSC_color_queries_BEL_and_ST_while_preserving_setters",
			in:   "\x1b]10;?\x07\x1b]11;?\x1b\\\x1b]12;?\x07\x1b]1337;ReportCellSize\x07\x1b]10;#ffffff\x07\x1b]0;title\x07\x1b]133;A\x07\x1b]7771;c\x07",
			want: "\x1b]10;#ffffff\x07\x1b]0;title\x07\x1b]133;A\x07\x1b]7771;c\x07",
		},
		{
			name: "DCS_DECRQSS_and_XTGETTCAP_stripped",
			in:   "pre\x1bP$qm\x1b\\\x1bP+q544e\x1b\\post",
			want: "prepost",
		},
		{
			name: "Normal_SGR_CUP_DECSET_KittyPushPop_preserved",
			in:   "\x1b[?1049h\x1b[1;24r\x1b[38;2;255;128;0mhi\x1b[>1u\x1b[<u\x1b[?25h\x1b[?1049l",
			want: "\x1b[?1049h\x1b[1;24r\x1b[38;2;255;128;0mhi\x1b[>1u\x1b[<u\x1b[?25h\x1b[?1049l",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_single_chunk", func(t *testing.T) {
			var f vtQueryStripper
			got := string(f.Filter([]byte(tc.in)))
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
		t.Run(tc.name+"_byte_by_byte", func(t *testing.T) {
			var f vtQueryStripper
			var out bytes.Buffer
			for i := 0; i < len(tc.in); i++ {
				out.Write(f.Filter([]byte{tc.in[i]}))
			}
			if got := out.String(); got != tc.want {
				t.Fatalf("byte-by-byte got %q, want %q", got, tc.want)
			}
		})
	}
}
