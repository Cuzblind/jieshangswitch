package clientruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
)

const (
	desktopRequestLimit = 256 << 10
	desktopReplyLimit   = 480 << 10 // includes the newline; Rust caps reads at 512 KiB
)

var errDesktopRequestTooLarge = errors.New("请求过大（上限 256 KiB）")

func readDesktopLine(reader *bufio.Reader, line []byte) ([]byte, error) {
	line = line[:0]
	oversized := false
	for {
		part, err := reader.ReadSlice('\n')
		if err == nil {
			part = part[:len(part)-1]
		}
		if !oversized {
			remaining := desktopRequestLimit - len(line)
			line = append(line, part[:min(len(part), remaining)]...)
			oversized = len(part) > remaining
		}
		if err == bufio.ErrBufferFull {
			continue // drain to the next newline even when over the limit
		}
		if err != nil && err != io.EOF {
			return line, err
		}
		if oversized {
			return line, errDesktopRequestTooLarge
		}
		if len(line) > 0 {
			return line, nil // accept a final request without a newline
		}
		return line, err
	}
}

// Rust writes the request ID ahead of large MCP payloads. Recover it from
// the retained prefix so the caller receives its error without a timeout.
func desktopRequestID(prefix []byte) string {
	decoder := json.NewDecoder(bytes.NewReader(prefix))
	if first, err := decoder.Token(); err != nil || first != json.Delim('{') {
		return ""
	}
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return ""
		}
		if field == "id" {
			var id string
			if decoder.Decode(&id) == nil && len(id) <= 64 {
				return id
			}
			return ""
		}
		var ignored json.RawMessage
		if decoder.Decode(&ignored) != nil {
			return ""
		}
	}
	return ""
}

type desktopPublisher struct {
	mu       sync.Mutex
	ctx      context.Context
	output   io.Writer
	app      *App
	previous desktopProgress
}

func (p *desktopPublisher) emitState(id, message string, changedOnly bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return
	}
	progress := p.app.desktopProgress()
	if changedOnly && reflect.DeepEqual(progress, p.previous) {
		return
	}
	s := p.app.desktopState(progress)
	if p.writeLocked(desktopReply{ID: id, State: &s, Error: message}) {
		p.previous = progress
	}
}

func (p *desktopPublisher) writeReply(reply desktopReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() == nil {
		p.writeLocked(reply)
	}
}

func (p *desktopPublisher) writeLocked(reply desktopReply) bool {
	frame, _ := desktopReplyFrame(reply)
	n, err := p.output.Write(frame)
	return n == len(frame) && err == nil
}

func desktopReplyFrame(reply desktopReply) ([]byte, bool) {
	marshal := func() ([]byte, bool) {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		// JSON pipe to a native reader. Keep the same <>& escaping as
		// the renderer so a single valid argument list fits a detail reply.
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(reply); err != nil || buffer.Len() > desktopReplyLimit {
			return nil, false
		}
		return buffer.Bytes(), true
	}
	if frame, ok := marshal(); ok {
		return frame, true
	}
	reply.Error = abbreviateDesktopText(reply.Error, 4096)
	if reply.State != nil {
		compact := *reply.State
		reply.State = &compact
		if len(compact.MCP) > 0 {
			originalMCP := compact.MCP
			compact.MCP = make(map[string][]MCPServer, len(originalMCP))
			for agent, rows := range originalMCP {
				compact.MCP[agent] = summarizeMCP(rows)
			}
			if frame, ok := marshal(); ok {
				return frame, true
			}
		}
		compact.Report = abbreviateDesktopText(compact.Report, 16<<10)
		if compact.Usage != nil {
			usage := *compact.Usage
			compact.Usage = &usage
			usage.Logs = usage.Logs[:min(len(usage.Logs), 24)]
		}
		if frame, ok := marshal(); ok {
			return frame, true
		}
		compact.Report = ""
		if compact.Usage != nil && compact.Usage.Logs != nil {
			compact.Usage.Logs = compact.Usage.Logs[:0]
		}
		if frame, ok := marshal(); ok {
			return frame, true
		}
		compact.SkillCatalog = nil
		if compact.Usage != nil && compact.Usage.Heatmap != nil {
			compact.Usage.Heatmap = compact.Usage.Heatmap[:0]
		}
		if frame, ok := marshal(); ok {
			return frame, true
		}
		compact.Usage = nil
		if frame, ok := marshal(); ok {
			return frame, true
		}
		// Keep the complete prompt library on every state reply.
		// An omitted panel must never look like an empty library.
		skills, _ := json.Marshal(compact.Skills)
		mcp, _ := json.Marshal(compact.MCP)
		if len(skills) > len(mcp) {
			compact.SkillsUnavailable, compact.Skills = len(compact.Skills) > 0, nil
		} else {
			compact.MCPUnavailable, compact.MCP = len(compact.MCP) > 0, nil
		}
		if frame, ok := marshal(); ok {
			return frame, true
		}
		compact.SkillsUnavailable = compact.SkillsUnavailable || len(compact.Skills) > 0
		compact.MCPUnavailable = compact.MCPUnavailable || len(compact.MCP) > 0
		compact.MCP, compact.Skills = nil, nil
		if frame, ok := marshal(); ok {
			return frame, true
		}
		compact.Catalogs = nil
		if frame, ok := marshal(); ok {
			return frame, true
		}
	}
	frame, _ := json.Marshal(desktopReply{ID: reply.ID, Error: "状态数据过大或无效，请刷新后重试"})
	return append(frame, '\n'), false
}

func abbreviateDesktopText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit/2]+"\n…（已截断）…\n"+s[len(s)-limit/2:], "")
}
