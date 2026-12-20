//go:build !windows

package clientruntime

import (
	"os"
	"path/filepath"
	"strings"
)

const pathBlockStart = "# jieshangai-path-start"
const pathBlockEnd = "# jieshangai-path-end"

func pathSeparator() rune { return os.PathSeparator }

func ensureUserPath(dir string) error { return updateShellPath(dir, true) }
func removeUserPath(dir string) error { return updateShellPath(dir, false) }

func updateShellPath(dir string, add bool) error {
	for _, name := range []string{".zprofile", ".bash_profile"} {
		path := filepath.Join(homeDir(), name)
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		text := string(data)
		next := editShellPath(text, dir, add)
		if next != text {
			if err := writeUserFile(path, []byte(next)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Only remove an intact block written by this client. An unmatched marker
// must not consume the rest of a user's startup file.
func editShellPath(text, dir string, add bool) string {
	export := func(p string) string { return "export PATH=" + shellQuote(p) + ":$PATH" }
	current, legacy := export(dir), export(legacyToolPathEntry())
	lines := strings.SplitAfter(text, "\n")
	line := func(i int) string { return strings.TrimSuffix(strings.TrimSuffix(lines[i], "\n"), "\r") }
	var out strings.Builder
	kept := false
	for i := 0; i < len(lines); i++ {
		if i+2 < len(lines) && line(i) == pathBlockStart && line(i+2) == pathBlockEnd && (line(i+1) == current || line(i+1) == legacy) {
			if add && !kept && line(i+1) == current {
				out.WriteString(lines[i] + lines[i+1] + lines[i+2])
				kept = true
			}
			i += 2
			continue
		}
		out.WriteString(lines[i])
	}
	if add && !kept {
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(pathBlockStart + "\n" + current + "\n" + pathBlockEnd + "\n")
	}
	return out.String()
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
