package anywhere

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLog(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func numberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "entry-%02d\n", i)
	}
	return b.String()
}

func TestLogTailSuffix(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
		absent  []string
	}{
		{"short log is shown whole", "first\nsecond\n", []string{"Last lines of server.log:", "  first\n  second"}, nil},
		{"blank lines and CRLF are dropped", "a\r\n\r\n\nb\r\n", []string{"  a\n  b"}, []string{"\r"}},
		{"only the last lines are kept", numberedLines(logTailLines + 5), []string{"entry-25", "entry-06"}, []string{"entry-05"}},
		{"empty log adds nothing", "", nil, nil},
		{"whitespace-only log adds nothing", " \n\n", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := logTailSuffix(writeLog(t, tt.content))

			if len(tt.want) == 0 && got != "" {
				t.Errorf("logTailSuffix() = %q, want empty", got)
			}
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("logTailSuffix() = %q, missing %q", got, w)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(got, a) {
					t.Errorf("logTailSuffix() = %q, should not contain %q", got, a)
				}
			}
		})
	}
}

func TestLogTailSuffix_MissingLog(t *testing.T) {
	if got := logTailSuffix(filepath.Join(t.TempDir(), "absent.log")); got != "" {
		t.Errorf("logTailSuffix() = %q, want empty for a missing log", got)
	}
}
