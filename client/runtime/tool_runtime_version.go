package clientruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func (s ToolStatus) needsGUIRecheck() bool {
	c := s.GUIInstall
	if c != nil && c.Status == "running" {
		return false
	}
	return s.GUIProbeFailed || s.GUIRegistrationIssue || c != nil && c.Failure != nil &&
		(c.Failure.Code == "probe" || c.Failure.Code == "channel" || c.Failure.Code == "permission" ||
			c.Failure.Code == "policy" || c.Failure.Code == "filesystem" || strings.EqualFold(c.Failure.NativeCode, "0X80073CF6"))
}

// Refresh when returning from another app or choosing a model. Never poll
// local sessions on a timer or wait for this evidence before opening a tool.
func (a *App) refreshRuntimeEvidence() {
	if a.env.inspectRuntime != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			a.env.inspectRuntime(ctx)
		}()
	}
	// Coming back from Windows Settings or the Store should refresh the
	// affected package even when the six-hour online check is not due.
	// refreshGUI coalesces probes and applies its short local cache.
	if a.env.GOOS != "windows" || a.env.ToolSnapshot == nil || a.env.inspectGUIContext == nil {
		return
	}
	for _, tool := range a.env.ToolSnapshot() {
		if !tool.needsGUIRecheck() {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), guiProbeTimeout)
			defer cancel()
			a.env.inspectGUIContext(ctx, tool.Agent)
		}()
	}
}

var modelVersionError = regexp.MustCompile(`(?i)\b(Claude Code|Codex(?: CLI)?) ([0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}) does not support this model; version ([0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}) or newer is required\b`)

// A downloaded directory alone is not evidence of a running version. Claude
// keeps several releases side by side, sometimes with a checksum subdirectory.
var claudeRuntimePath = regexp.MustCompile(`(?i)^claude-code/([0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5})/(?:[0-9a-f]{12}/)?(?:claude\.app/Contents/MacOS/)?claude(?:\.exe)?$`)

func runningClaudeVersion(images []string, roots [][2]string) string {
	version := ""
	for _, image := range images {
		for _, pair := range roots {
			for _, root := range pair {
				rel, err := filepath.Rel(root, image)
				if err != nil || !filepath.IsAbs(root) {
					continue
				}
				match := claudeRuntimePath.FindStringSubmatch(filepath.ToSlash(rel))
				if match == nil {
					continue
				}
				if version != "" && version != match[1] {
					return ""
				} // ambiguous sessions
				version = match[1]
			}
		}
	}
	return version
}

// Only inspect the metadata prefix of a local desktop rollout. No prompts,
// instructions or raw fields are returned, logged or persisted.
var codexRuntimeVersion = regexp.MustCompile(`^[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}(?:-[a-zA-Z0-9.-]{1,24})?$`)

func codexHeader(r io.Reader) (string, time.Time) {
	prefix, _ := bufio.NewReaderSize(io.LimitReader(r, 4096), 4096).ReadSlice('\n')
	d := json.NewDecoder(bytes.NewReader(prefix))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return "", time.Time{}
	}
	var kind string
	for d.More() {
		key, err := d.Token()
		if err != nil {
			break
		}
		if key == "payload" && kind == "session_meta" {
			if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
				break
			}
			var version, origin, source, stamp string
			for d.More() {
				k, err := d.Token()
				if err != nil {
					break
				}
				var discard json.RawMessage
				var dst any = &discard
				switch k {
				case "originator":
					dst = &origin
				case "source":
					dst = &source
				case "timestamp":
					dst = &stamp
				case "cli_version":
					dst = &version
				case "base_instructions":
					return "", time.Time{}
				}
				if d.Decode(dst) != nil {
					break
				}
				if origin == "Codex Desktop" && source == "vscode" && codexRuntimeVersion.MatchString(version) && stamp != "" {
					t, err := time.Parse(time.RFC3339Nano, stamp)
					if err == nil {
						return version, t
					}
					break
				}
			}
			break
		}
		if key == "type" {
			if d.Decode(&kind) != nil {
				break
			}
		} else {
			var skip json.RawMessage
			if d.Decode(&skip) != nil {
				break
			}
		}
	}
	return "", time.Time{}
}

func recentCodexVersion(ctx context.Context, home string, now time.Time) (string, string) {
	var newest time.Time
	var version string
	for _, day := range []time.Time{now, now.AddDate(0, 0, -1)} {
		if version != "" || ctx.Err() != nil {
			break
		}
		dir := filepath.Join(home, ".codex", "sessions", day.Format("2006/01/02"))
		if !plainClaudePath(home, dir, true, runtimeLink) {
			continue
		}
		f, err := os.Open(dir)
		if err != nil {
			continue
		}
		names, _ := f.Readdirnames(1024)
		f.Close()
		sort.Sort(sort.Reverse(sort.StringSlice(names)))
		budget := 24
		for _, name := range names {
			if ctx.Err() != nil || budget == 0 {
				break
			}
			if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			budget--
			path := filepath.Join(dir, name)
			if !plainClaudePath(home, path, false, runtimeLink) {
				continue
			}
			file, _, err := openClaudePickerLog(path)
			if err != nil {
				continue
			}
			v, at := codexHeader(file)
			file.Close()
			if v != "" && at.After(newest) && !at.After(now) && now.Sub(at) < 24*time.Hour {
				version, newest = v, at
			}
		}
	}
	if version == "" {
		return "", ""
	}
	return version, newest.UTC().Format(time.RFC3339)
}

func (m *toolManager) inspectRuntime(ctx context.Context) {
	if m.isolate || !m.runtimeMu.TryLock() {
		return
	}
	defer m.runtimeMu.Unlock()
	for _, agent := range []string{"claude", "codex"} {
		before := m.state(agent)
		if !before.GUIInstalled || ctx.Err() != nil {
			continue
		}
		var version, stamp string
		if agent == "claude" {
			version = runningClaudeVersion(claudeImages(ctx), guiConfigRootCandidates())
		} else {
			version, stamp = recentCodexVersion(ctx, homeDir(), time.Now())
		}
		m.mu.Lock()
		s := m.states[agent]
		if ctx.Err() == nil && s.GUIInstalled && before.GUIVersion == s.GUIVersion {
			s.RuntimeVersion, s.RuntimeAt = version, stamp
			m.states[agent] = s
		}
		m.mu.Unlock()
	}
}
