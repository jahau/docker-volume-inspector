package render

import "testing"

func TestSafe(t *testing.T) {
	cases := map[string]string{
		"plain_name-1.0":  "plain_name-1.0",
		"a\x1b[31mb":      `a\x1b[31mb`,
		"bell\x07":        `bell\x07`,
		"cr\rlf\n":        `cr\x0dlf\x0a`,
		"bidi\u202egnp":   `bidi\u202egnp`,
		"bad\xffutf8":     `bad\xffutf8`,
		"c1\u009bcontrol": `c1\x9bcontrol`,
		"ünïcödé ok":      "ünïcödé ok",
	}
	for in, want := range cases {
		if got := Safe(in); got != want {
			t.Errorf("Safe(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBytes(t *testing.T) {
	cases := map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 52428800: "50.0 MiB", 1 << 40: "1.0 TiB", -2048: "-2.0 KiB"}
	for in, want := range cases {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
}
