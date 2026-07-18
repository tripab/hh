package launchd

import (
	"strings"
	"testing"
)

func TestPlistGolden(t *testing.T) {
	got := Plist("dev.alice.hh", "/Users/alice/My Tools/hh", "/Users/alice/Library/Logs/hh")
	want := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>dev.alice.hh</string>
	<key>ProgramArguments</key>
	<array>
		<string>/Users/alice/My Tools/hh</string>
		<string>daemon</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>/Users/alice/Library/Logs/hh/daemon.log</string>
	<key>StandardErrorPath</key>
	<string>/Users/alice/Library/Logs/hh/daemon.err.log</string>
</dict>
</plist>
`
	if got != want {
		t.Errorf("plist mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestPlistEscapesXML(t *testing.T) {
	got := Plist("dev.a.hh", `/tmp/<&">/hh`, "/tmp/logs")
	if strings.Contains(got, `<&`) {
		t.Error("unescaped XML metacharacters in plist")
	}
	if !strings.Contains(got, "&lt;&amp;&#34;&gt;") {
		t.Errorf("expected escaped path, got:\n%s", got)
	}
}

func TestLabelSanitizes(t *testing.T) {
	cases := map[string]string{
		"alice":       "dev.alice.hh",
		"alice.smith": "dev.alicesmith.hh", // dots would break the reverse-DNS label
		"a b/c":       "dev.abc.hh",
		"日本":          "dev.user.hh",
	}
	for in, want := range cases {
		if got := Label(in); got != want {
			t.Errorf("Label(%q) = %q, want %q", in, got, want)
		}
	}
}
