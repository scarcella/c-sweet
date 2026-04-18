package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const groupingSystemPrompt = `You group concurrent coding sessions into pragmatic workstreams for an operator dashboard.

Rules:
- Return only valid JSON.
- Use short category titles in kebab-case where possible.
- Every session number must appear exactly once.
- Do not omit sessions.
- Do not duplicate sessions across groups.
- Put unrelated or ambiguous sessions into "generic".

Preferred format:
{
  "groups": [
    {"title": "front-end-redesign", "members": [1, 3, 6]},
    {"title": "data-scraping", "members": [2, 5]},
    {"title": "generic", "members": [4]}
  ]
}`

const (
	groupingRetryInterval  = 30 * time.Second
	groupingRequestTimeout = 45 * time.Second
	groupingSummaryMaxLen  = 96
)

var groupingLogMu sync.Mutex

type SessionGroup struct {
	Title    string
	AgentIDs []string
}

type rawSessionGroup struct {
	Title   string `json:"title"`
	Members []int  `json:"members"`
}

type groupingMsg struct {
	fingerprint         string
	agentSetFingerprint string
	groups              []SessionGroup
	err                 error
}

type groupingPromptSession struct {
	Number   int
	ID       string
	Project  string
	Provider string
	State    string
	Summary  string
}

func shouldInferGroups(agents []Agent) bool {
	if os.Getenv("OPENROUTER_API_KEY") == "" || len(agents) < 2 {
		logGroupingf("skip infer: api_key=%t agents=%d", os.Getenv("OPENROUTER_API_KEY") != "", len(agents))
		return false
	}

	described := 0
	for _, a := range agents {
		if sessionGroupingText(a) != "" {
			described++
		}
	}
	logGroupingf("infer eligibility: agents=%d described=%d", len(agents), described)
	return described >= 2
}

func groupingFingerprint(agents []Agent) string {
	var b strings.Builder
	for _, a := range agents {
		b.WriteString(a.ID)
		b.WriteByte('|')
		b.WriteString(a.State)
		b.WriteByte('|')
		b.WriteString(a.Summary)
		b.WriteByte('|')
		b.WriteString(a.Detail)
		b.WriteByte('|')
		b.WriteString(a.Task)
		b.WriteByte('\n')
	}
	return b.String()
}

func groupingAgentSetFingerprint(agents []Agent) string {
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, "\n")
}

func groupingCmd(fingerprint string, agents []Agent) tea.Cmd {
	snapshot := append([]Agent(nil), agents...)
	agentSetFingerprint := groupingAgentSetFingerprint(snapshot)
	return func() tea.Msg {
		logGroupingf("request start: agents=%d fingerprint=%q agent_set=%q", len(snapshot), shortFingerprint(fingerprint), shortFingerprint(agentSetFingerprint))
		ctx, cancel := context.WithTimeout(context.Background(), groupingRequestTimeout)
		defer cancel()

		groups, err := inferSessionGroups(ctx, snapshot)
		if err != nil {
			logGroupingf("request error: fingerprint=%q err=%v", shortFingerprint(fingerprint), err)
		} else {
			logGroupingf("request success: fingerprint=%q groups=%s", shortFingerprint(fingerprint), describeGroups(groups))
		}
		return groupingMsg{
			fingerprint:         fingerprint,
			agentSetFingerprint: agentSetFingerprint,
			groups:              groups,
			err:                 err,
		}
	}
}

func inferSessionGroups(ctx context.Context, agents []Agent) ([]SessionGroup, error) {
	if !shouldInferGroups(agents) {
		return nil, nil
	}

	promptSessions := make([]groupingPromptSession, 0, len(agents))
	numberToAgent := make(map[int]string, len(agents))
	for i, a := range agents {
		number := i + 1
		project := filepath.Base(a.CWD)
		if project == "" || project == "." || project == "/" {
			project = a.CWD
		}
		promptSessions = append(promptSessions, groupingPromptSession{
			Number:   number,
			ID:       a.ID,
			Project:  project,
			Provider: providerNameForAgent(a),
			State:    a.State,
			Summary:  sessionGroupingText(a),
		})
		numberToAgent[number] = a.ID
	}

	content, err := callGroupingOpenRouter(ctx, promptSessions)
	if err != nil {
		return nil, err
	}
	logGroupingf("response content: %s", truncateForLog(content, 500))

	return parseSessionGroups(content, numberToAgent)
}

func callGroupingOpenRouter(ctx context.Context, sessions []groupingPromptSession) (string, error) {
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	if apiKey == "" {
		return "", fmt.Errorf("OPENROUTER_API_KEY not set")
	}

	body := map[string]any{
		"model": defaultModel,
		"messages": []map[string]string{
			{"role": "system", "content": groupingSystemPrompt},
			{"role": "user", "content": buildGroupingPrompt(sessions)},
		},
		"temperature": 0,
		"max_tokens":  256,
	}

	jsonBody, err := json.Marshal(body)
	if err != nil {
		return "", err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", openRouterURL, bytes.NewReader(jsonBody))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	logGroupingf("openrouter status=%d body=%s", resp.StatusCode, truncateForLog(string(respBody), 500))
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("openrouter grouping: %d — %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("parse grouping response: %w", err)
	}
	if len(result.Choices) == 0 {
		return "", fmt.Errorf("no choices in grouping response")
	}

	content := strings.TrimSpace(result.Choices[0].Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	return strings.TrimSpace(content), nil
}

func buildGroupingPrompt(sessions []groupingPromptSession) string {
	var lines []string
	for _, s := range sessions {
		lines = append(lines, fmt.Sprintf("%d. project=%s | provider=%s | state=%s | summary=%s",
			s.Number, s.Project, s.Provider, s.State, compactGroupingSummary(s.Summary)))
	}

	return fmt.Sprintf(`Group these live coding sessions into workstreams for a dashboard.

Sessions:
%s

Return JSON only.
Every session number from 1 to %d must appear exactly once.
Use "generic" for leftovers.`, strings.Join(lines, "\n"), len(sessions))
}

func parseSessionGroups(content string, numberToAgent map[int]string) ([]SessionGroup, error) {
	var wrapped struct {
		Groups []rawSessionGroup `json:"groups"`
	}
	if err := json.Unmarshal([]byte(content), &wrapped); err == nil && len(wrapped.Groups) > 0 {
		logGroupingf("parsed wrapped groups: %s", describeRawGroups(wrapped.Groups))
		return normalizeSessionGroups(wrapped.Groups, numberToAgent), nil
	}

	var asMap map[string][]int
	if err := json.Unmarshal([]byte(content), &asMap); err == nil && len(asMap) > 0 {
		groups := make([]rawSessionGroup, 0, len(asMap))
		for title, members := range asMap {
			groups = append(groups, rawSessionGroup{Title: title, Members: members})
		}
		sort.Slice(groups, func(i, j int) bool {
			return groups[i].Title < groups[j].Title
		})
		logGroupingf("parsed map groups: %s", describeRawGroups(groups))
		return normalizeSessionGroups(groups, numberToAgent), nil
	}

	logGroupingf("parse failure: %s", truncateForLog(content, 500))
	return nil, fmt.Errorf("invalid grouping JSON: %s", content)
}

func normalizeSessionGroups(groups []rawSessionGroup, numberToAgent map[int]string) []SessionGroup {
	used := make(map[string]bool, len(numberToAgent))
	result := make([]SessionGroup, 0, len(groups)+1)

	for _, g := range groups {
		title := normalizeGroupTitle(g.Title)
		if title == "" {
			title = "Generic"
		}

		agentIDs := make([]string, 0, len(g.Members))
		for _, number := range g.Members {
			agentID, ok := numberToAgent[number]
			if !ok || used[agentID] {
				continue
			}
			used[agentID] = true
			agentIDs = append(agentIDs, agentID)
		}

		if len(agentIDs) > 0 {
			result = append(result, SessionGroup{
				Title:    title,
				AgentIDs: agentIDs,
			})
		}
	}

	var leftover []string
	keys := make([]int, 0, len(numberToAgent))
	for number := range numberToAgent {
		keys = append(keys, number)
	}
	sort.Ints(keys)
	for _, number := range keys {
		agentID := numberToAgent[number]
		if !used[agentID] {
			leftover = append(leftover, agentID)
		}
	}
	if len(leftover) > 0 {
		result = append(result, SessionGroup{
			Title:    "Generic",
			AgentIDs: leftover,
		})
	}

	return result
}

func normalizeGroupTitle(title string) string {
	title = strings.TrimSpace(title)
	title = strings.Trim(title, `"`)
	if title == "" {
		return ""
	}
	if strings.EqualFold(title, "generic") {
		return "Generic"
	}
	return title
}

func sessionGroupingText(a Agent) string {
	switch {
	case a.Summary != "":
		return a.Summary
	case a.Detail != "":
		return a.Detail
	case a.Task != "":
		return a.Task
	default:
		project := filepath.Base(a.CWD)
		if project == "" || project == "." || project == "/" {
			project = a.CWD
		}
		return project
	}
}

func providerNameForAgent(a Agent) string {
	provider, _, _ := strings.Cut(a.Name, "/")
	if provider != "" {
		return provider
	}
	if a.Command != "" {
		return a.Command
	}
	return "unknown"
}

func compactGroupingSummary(summary string) string {
	summary = strings.Join(strings.Fields(summary), " ")
	return truncateForLog(summary, groupingSummaryMaxLen)
}

func logGroupingf(format string, args ...any) {
	groupingLogMu.Lock()
	defer groupingLogMu.Unlock()

	logPath, err := groupingLogPath()
	if err != nil {
		return
	}
	if err := ensureParentDir(logPath); err != nil {
		return
	}

	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()

	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func truncateForLog(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\n", `\n`)
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

func shortFingerprint(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

func describeGroups(groups []SessionGroup) string {
	if len(groups) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		parts = append(parts, fmt.Sprintf("%s=%d", normalizeGroupTitle(g.Title), len(g.AgentIDs)))
	}
	return strings.Join(parts, ", ")
}

func describeRawGroups(groups []rawSessionGroup) string {
	if len(groups) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		parts = append(parts, fmt.Sprintf("%s=%v", normalizeGroupTitle(g.Title), g.Members))
	}
	return strings.Join(parts, ", ")
}
