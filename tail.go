package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// tailTranscript tails a JSONL transcript file, parses events,
// and writes formatted summaries into the ring buffer for the LLM.
func tailTranscript(ctx context.Context, path string, buf *RingBuf) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	// seek to near the end — we want recent events, not full history
	info, err := f.Stat()
	if err != nil {
		return
	}
	// read last 32KB at most
	offset := info.Size() - 32*1024
	if offset < 0 {
		offset = 0
	}
	f.Seek(offset, io.SeekStart)

	// if we seeked mid-line, skip to next newline
	if offset > 0 {
		reader := bufio.NewReader(f)
		reader.ReadString('\n') // discard partial line

		// now read remaining buffered content as "initial catch-up"
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			formatted := formatTranscriptLine(strings.TrimSpace(line))
			if formatted != "" {
				buf.Write([]byte(formatted + "\n"))
			}
		}
	}

	// now tail for new lines
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		line := make([]byte, 0, 4096)
		tmp := make([]byte, 1)
		for {
			n, err := f.Read(tmp)
			if n > 0 {
				if tmp[0] == '\n' {
					break
				}
				line = append(line, tmp[0])
				continue
			}
			if err != nil {
				// EOF — wait and retry
				select {
				case <-ctx.Done():
					return
				case <-time.After(1 * time.Second):
				}
				continue
			}
		}

		formatted := formatTranscriptLine(strings.TrimSpace(string(line)))
		if formatted != "" {
			buf.Write([]byte(formatted + "\n"))
		}
	}
}

// formatTranscriptLine parses a JSONL line from either Codex or Claude
// transcripts and returns a human-readable summary, or "" to skip.
func formatTranscriptLine(line string) string {
	if line == "" {
		return ""
	}

	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return ""
	}

	// detect format by top-level keys
	if _, ok := raw["payload"]; ok {
		return formatCodexLine(raw)
	}
	if _, ok := raw["message"]; ok {
		return formatClaudeLine(raw)
	}
	return ""
}

func formatCodexLine(raw map[string]any) string {
	payload, ok := raw["payload"].(map[string]any)
	if !ok {
		return ""
	}

	typ, _ := payload["type"].(string)
	switch typ {
	case "function_call":
		name, _ := payload["name"].(string)
		args, _ := payload["arguments"].(string)
		if len(args) > 120 {
			args = args[:120] + "..."
		}
		return fmt.Sprintf("[codex:tool] %s: %s", name, args)

	case "function_call_output":
		output, _ := payload["output"].(string)
		if len(output) > 200 {
			output = output[:200] + "..."
		}
		return fmt.Sprintf("[codex:result] %s", truncateLines(output, 3))

	case "agent_message":
		msg, _ := payload["message"].(string)
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		return fmt.Sprintf("[codex:msg] %s", firstLine(msg))

	case "task_complete":
		return "[codex:done] turn complete"

	default:
		return "" // skip reasoning, token_count, etc.
	}
}

func formatClaudeLine(raw map[string]any) string {
	msgType, _ := raw["type"].(string)
	msg, ok := raw["message"].(map[string]any)
	if !ok {
		return ""
	}

	role, _ := msg["role"].(string)
	content, _ := msg["content"].([]any)

	for _, c := range content {
		block, ok := c.(map[string]any)
		if !ok {
			continue
		}
		blockType, _ := block["type"].(string)

		switch blockType {
		case "text":
			if role == "assistant" && msgType == "assistant" {
				text, _ := block["text"].(string)
				if len(text) > 200 {
					text = text[:200] + "..."
				}
				return fmt.Sprintf("[claude:msg] %s", firstLine(text))
			}

		case "tool_use":
			name, _ := block["name"].(string)
			input, _ := block["input"].(map[string]any)
			summary := toolInputSummary(name, input)
			return fmt.Sprintf("[claude:tool] %s: %s", name, summary)

		case "tool_result":
			content, _ := block["content"].(string)
			if len(content) > 200 {
				content = content[:200] + "..."
			}
			isErr, _ := block["is_error"].(bool)
			if isErr {
				return fmt.Sprintf("[claude:error] %s", firstLine(content))
			}
			return fmt.Sprintf("[claude:result] %s", firstLine(content))
		}
	}
	return ""
}

func toolInputSummary(name string, input map[string]any) string {
	switch name {
	case "Bash":
		cmd, _ := input["command"].(string)
		if len(cmd) > 100 {
			cmd = cmd[:100] + "..."
		}
		return cmd
	case "Read":
		path, _ := input["file_path"].(string)
		return path
	case "Edit":
		path, _ := input["file_path"].(string)
		return path
	case "Write":
		path, _ := input["file_path"].(string)
		return path
	case "Grep":
		pattern, _ := input["pattern"].(string)
		return fmt.Sprintf("/%s/", pattern)
	case "Glob":
		pattern, _ := input["pattern"].(string)
		return pattern
	default:
		b, _ := json.Marshal(input)
		s := string(b)
		if len(s) > 100 {
			s = s[:100] + "..."
		}
		return s
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func truncateLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}
