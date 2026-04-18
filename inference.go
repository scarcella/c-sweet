package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	openRouterURL         = "https://openrouter.ai/api/v1/chat/completions"
	defaultModel          = "qwen/qwen3-8b"
	inferenceInterval     = 30 * time.Second
	idleBackoff           = 5 * time.Minute
	inferenceErrorBackoff = 30 * time.Second
)

const systemPrompt = `You observe coding agents and write short status lines for a management dashboard. Be specific and descriptive but concise — 5-12 words. Include what and where. No filler words like "the", "currently", "is", "has been".

Good: "fixing CORS headers in auth middleware", "migrating UserProfile table to new schema", "stuck on webhook signature verification test", "refactoring payment flow; tests passing", "reading uk-caselaw repo structure and docs"
Bad: "The agent is working on fixing things", "running tests", "done", "making progress on the task"

Respond with only valid JSON. Do not use thinking tags or chain-of-thought.`

type SummaryRequest struct {
	Name        string
	Task        string
	CWD         string
	Output      string
	Files       []string
	PrevSummary string
}

type SummaryResponse struct {
	State    string  `json:"state"`
	Summary  string  `json:"summary"`
	Detail   string  `json:"detail"`
	Blocker  *string `json:"blocker"`
	Progress string  `json:"progress"`
}

func buildUserPrompt(req SummaryRequest) string {
	taskStr := req.Task
	if taskStr == "" {
		taskStr = "unspecified"
	}

	filesStr := "none"
	if len(req.Files) > 0 {
		filesStr = strings.Join(req.Files, "\n")
	}

	prevStr := req.PrevSummary
	if prevStr == "" {
		prevStr = "none — first observation"
	}

	output := req.Output
	lines := strings.Split(output, "\n")
	if len(lines) > 100 {
		lines = lines[len(lines)-100:]
		output = strings.Join(lines, "\n")
	}

	return fmt.Sprintf(`Agent: %s | Task: %s
Directory: %s

Recent terminal output (last ~60s):
%s

Files changed since last check:
%s

Previous summary:
%s

Return JSON:
{
  "state": "active|blocked|idle|done|errored",
  "summary": "5-12 words, specific. e.g. 'fixing CORS headers in auth middleware' or 'migrating UserProfile table to new schema'",
  "detail": "1 sentence. what changed since last update.",
  "blocker": "string or null",
  "progress": "progressing|stuck|uncertain"
}`, req.Name, taskStr, req.CWD, output, filesStr, prevStr)
}

func callOpenRouter(ctx context.Context, req SummaryRequest) (*SummaryResponse, error) {
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	if apiKey == "" {
		return nil, fmt.Errorf("OPENROUTER_API_KEY not set")
	}

	body := map[string]any{
		"model": defaultModel,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": buildUserPrompt(req)},
		},
		"temperature": 0,
		"max_tokens":  256,
	}

	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", openRouterURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("openrouter: %d — %s", resp.StatusCode, string(respBody))
	}

	// parse the OpenAI-compatible response
	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	if len(result.Choices) == 0 {
		return nil, fmt.Errorf("no choices in response")
	}

	content := result.Choices[0].Message.Content
	// strip markdown code fences if present
	content = strings.TrimSpace(content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)

	var summary SummaryResponse
	if err := json.Unmarshal([]byte(content), &summary); err != nil {
		return nil, fmt.Errorf("parse summary JSON: %w (content: %s)", err, content)
	}
	return &summary, nil
}

func runInferenceLoop(ctx context.Context, db *sql.DB, agentID, name, task, cwd string, buf *RingBuf, watcher *Watcher) {
	// wait for tailer to populate the buffer
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
	}

	// if buffer is still empty, wait a bit more — tailer may be reading a large transcript
	if buf.String() == "" {
		select {
		case <-ctx.Done():
			return
		case <-time.After(7 * time.Second):
		}
	}

	var prevSummary string
	var lastOutput string
	ranOnce := false

	for {
		// get current output
		rawOutput := buf.String()
		output := StripANSI(rawOutput)

		// if nothing changed and we've already run once, mark idle and back off
		if output == lastOutput && ranOnce {
			updateAgentState(db, agentID, "idle")
			select {
			case <-ctx.Done():
				return
			case <-time.After(idleBackoff):
			}
			continue
		}

		// if buffer is empty, skip but don't count as a real run
		if output == "" {
			select {
			case <-ctx.Done():
				return
			case <-time.After(inferenceInterval):
			}
			continue
		}

		lastOutput = output

		var files []string
		if watcher != nil {
			files = watcher.ChangedFiles()
		}

		req := SummaryRequest{
			Name:        name,
			Task:        task,
			CWD:         cwd,
			Output:      output,
			Files:       files,
			PrevSummary: prevSummary,
		}

		resp, err := callOpenRouter(ctx, req)
		if err != nil {
			// log but don't crash — inference is best-effort
			insertEvent(db, agentID, "inference_error", err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(inferenceErrorBackoff):
			}
			continue
		}

		blocker := ""
		if resp.Blocker != nil {
			blocker = *resp.Blocker
		}

		updateAgentSummary(db, agentID, resp.State, resp.Summary, resp.Detail, blocker, resp.Progress)

		// store the inference as an event
		data, _ := json.Marshal(resp)
		insertEvent(db, agentID, "llm_summary", string(data))

		prevSummary = resp.Summary
		ranOnce = true

		// wait before next check
		select {
		case <-ctx.Done():
			return
		case <-time.After(inferenceInterval):
		}
	}
}
