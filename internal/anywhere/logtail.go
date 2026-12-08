package anywhere

import (
	"os"
	"strings"
)

// logTailLines is how many trailing log lines a launch failure quotes: enough
// to show the wrapper's fatal error without dumping the whole log.
const logTailLines = 20

// logTailSuffix returns the last lines of the log at path formatted to append
// to an error message, or "" when the log is missing or has no content. A
// failed launch is rolled back, so the reader should not need a second command
// to learn why.
func logTailSuffix(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" {
			lines = append(lines, "  "+line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > logTailLines {
		lines = lines[len(lines)-logTailLines:]
	}
	return "\nLast lines of server.log:\n" + strings.Join(lines, "\n")
}
