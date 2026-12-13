package clientruntime

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	pickerLogLimit  = 512 << 10
	pickerLogAnchor = 128
)

// Capture immediately before activation. Keep no log text or open handle:
// Claude must still be able to rotate its own log on Windows.
type claudePickerCursor struct {
	path   string
	file   os.FileInfo
	anchor [sha256.Size]byte
}

type claudePickerResult struct {
	Kind  string
	Count int
}

func captureClaudePickerLog(dir string) claudePickerCursor {
	if !filepath.IsAbs(dir) {
		return claudePickerCursor{}
	}
	path := filepath.Join(dir, "logs", "main.log")
	f, info, err := openClaudePickerLog(path)
	if os.IsNotExist(err) {
		return claudePickerCursor{path: path} // first run
	}
	if err != nil {
		return claudePickerCursor{}
	}
	defer f.Close()
	tail := make([]byte, min(info.Size(), pickerLogAnchor))
	if _, err := f.ReadAt(tail, info.Size()-int64(len(tail))); err != nil {
		return claudePickerCursor{}
	}
	return claudePickerCursor{path: path, file: info, anchor: sha256.Sum256(tail)}
}

func openClaudePickerLog(path string) (*os.File, os.FileInfo, error) {
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	if !dir.IsDir() {
		return nil, nil, os.ErrInvalid
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		f.Close()
		return nil, nil, os.ErrInvalid
	}
	return f, info, nil
}

// An unavailable log or a lost cursor is inconclusive. In particular, never
// fall back to scanning an entire previous session for a successful picker.
func readClaudePickerLog(cursor claudePickerCursor) claudePickerResult {
	var unknown claudePickerResult
	if cursor.path == "" {
		return unknown
	}
	f, info, err := openClaudePickerLog(cursor.path)
	if err != nil {
		return unknown
	}
	defer f.Close()
	var start int64
	if cursor.file != nil {
		if !os.SameFile(cursor.file, info) {
			return unknown
		}
		start = cursor.file.Size()
	}
	if delta := info.Size() - start; delta <= 0 || delta > pickerLogLimit {
		return unknown
	}
	anchor := min(start, pickerLogAnchor)
	raw := make([]byte, info.Size()-start+anchor)
	if _, err := f.ReadAt(raw, start-anchor); err != nil {
		return unknown
	}
	if anchor > 0 {
		if sha256.Sum256(raw[:anchor]) != cursor.anchor {
			return unknown // truncated and rewritten on the same file
		}
		if raw[anchor-1] != '\n' {
			// Never interpret a continuation of a pre-launch line as an event.
			_, rest, _ := bytes.Cut(raw[anchor:], []byte{'\n'})
			return parseClaudePickerLog(rest)
		}
	}
	return parseClaudePickerLog(raw[anchor:])
}

// Accept only complete, tagged log records. Messages may contain user data,
// including strings that look like a picker result, and must never be relayed.
var pickerLogPrefix = regexp.MustCompile(`^(?:\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d{3})?[ \t]+)?(?:\[(?:info|warn|error|debug)\][ \t]+)?\[(managedConfig|custom-3p)\] (.*)$`)
var pickerLogDiscovery = regexp.MustCompile(`^Model discovery: .{1,240}; picker = ([0-9]{1,6}) \((inferenceModels|discovery|session host|empty)\)$`)
var pickerOtherConfig = regexp.MustCompile(`\b(?:type|configSource)\W+(?:managed|bootstrap|none)\b|\bremote\W+true\b`)

func parseClaudePickerLog(data []byte) claudePickerResult {
	var result claudePickerResult
	var started, failed, otherConfig bool
	var fields int
	for line := range bytes.Lines(data) {
		if line[len(line)-1] != '\n' {
			break
		}
		// Electron can format source metadata on separate indented lines.
		if fields > 0 && (line[0] == ' ' || line[0] == '\t') {
			otherConfig = otherConfig || pickerOtherConfig.Match(line)
			fields--
			continue
		}
		fields = 0
		if !bytes.Contains(line, []byte("[managedConfig]")) && !bytes.Contains(line, []byte("[custom-3p]")) {
			continue
		}
		record := pickerLogPrefix.FindStringSubmatch(strings.TrimSpace(string(line)))
		if record == nil {
			continue
		}
		msg := record[2]
		if strings.HasSuffix(msg, "{") && (strings.HasPrefix(msg, "configuration at launch") || strings.HasPrefix(msg, "Credentials loaded")) {
			fields = 12
		}
		if record[1] == "managedConfig" {
			switch {
			case strings.HasPrefix(msg, "configuration at launch"):
				// Config library errors can precede the launch summary. Preserve
				// those from this activation, but reset on a subsequent launch.
				if started {
					failed, result = false, claudePickerResult{}
				}
				started, otherConfig = true, pickerOtherConfig.MatchString(msg)
			case strings.HasPrefix(msg, "Failed to read config library"), strings.HasPrefix(msg, "Managed configuration is invalid"):
				failed, result = true, claudePickerResult{Kind: "config"}
			}
			continue
		}
		if !started || failed {
			continue
		}
		switch {
		case strings.HasPrefix(msg, "Credentials loaded"):
			otherConfig = otherConfig || pickerOtherConfig.MatchString(msg)
		case strings.HasPrefix(msg, "Credentials read failed"), strings.HasPrefix(msg, "3P mode active (degraded"), strings.HasPrefix(msg, "Model discovery: no credential"):
			failed, result = true, claudePickerResult{Kind: "credentials"}
		case strings.HasPrefix(msg, "credential rejected by server"), strings.HasPrefix(msg, "Model discovery: failed (auth"):
			failed, result = true, claudePickerResult{Kind: "rejected"}
		default:
			match := pickerLogDiscovery.FindStringSubmatch(msg)
			if match == nil {
				continue
			}
			count, _ := strconv.Atoi(match[1])
			switch {
			case count == 0:
				result = claudePickerResult{Kind: "empty"}
			case match[2] == "inferenceModels" && !otherConfig:
				result = claudePickerResult{Kind: "loaded", Count: count}
			case match[2] == "empty":
				result = claudePickerResult{}
			default:
				result = claudePickerResult{Kind: "other-source", Count: count}
			}
		}
	}
	if !started {
		return claudePickerResult{}
	}
	if otherConfig && result.Kind != "" && result.Kind != "config" {
		return claudePickerResult{Kind: "other-source", Count: result.Count}
	}
	return result
}
