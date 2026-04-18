package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ── palette ────────────────────────────────────────────
//
// Almost monochrome. Color is reserved for state dots only.
// Everything else is a shade of grey. This forces hierarchy
// through weight and brightness, not hue.

var (
	fg0 = lipgloss.Color("#e0e0e0") // primary text
	fg1 = lipgloss.Color("#a0a0a0") // secondary
	fg2 = lipgloss.Color("#707070") // tertiary
	fg3 = lipgloss.Color("#484848") // faint / rules
	fg4 = lipgloss.Color("#333333") // near-invisible

	accent    = lipgloss.Color("#7daea3") // muted teal — selected indicator
	dotGreen  = lipgloss.Color("#a9b665") // state: active
	dotYellow = lipgloss.Color("#d8a657") // state: idle
	dotRed    = lipgloss.Color("#ea6962") // state: blocked / errored
)

// ── state rendering ────────────────────────────────────

func dot(state string) string {
	switch state {
	case "active":
		return lipgloss.NewStyle().Foreground(dotGreen).Render("●")
	case "blocked":
		return lipgloss.NewStyle().Foreground(dotRed).Render("●")
	case "idle":
		return lipgloss.NewStyle().Foreground(dotYellow).Render("●")
	case "done":
		return lipgloss.NewStyle().Foreground(fg3).Render("●")
	case "errored":
		return lipgloss.NewStyle().Foreground(dotRed).Render("✕")
	default:
		return lipgloss.NewStyle().Foreground(fg3).Render("·")
	}
}

func stateLabel(state string) string {
	c := fg2
	switch state {
	case "active":
		c = dotGreen
	case "blocked", "errored":
		c = dotRed
	case "idle":
		c = dotYellow
	}
	return lipgloss.NewStyle().Foreground(c).Render(state)
}

// ── model ──────────────────────────────────────────────

type tickMsg time.Time

type provenanceInfo struct {
	source     string
	signals    string
	summary    string
	transcript string
}

type agentGroup struct {
	Title  string
	Agents []Agent
}

type model struct {
	db                          *sql.DB
	agents                      []Agent
	groups                      []SessionGroup
	cursor                      int
	offset                      int
	detail                      bool
	width                       int
	height                      int
	groupingFingerprint         string
	groupingAgentSetFingerprint string
	groupingPending             bool
	groupingPendingFingerprint  string
	groupingPendingAgentSet     string
	groupingAttemptFingerprint  string
	groupingAttemptAgentSet     string
	groupingLastAttempt         time.Time
}

func newModel(db *sql.DB) model {
	agents, _ := listAgents(db)
	m := model{db: db, agents: agents, width: 100, height: 30}
	m.syncCursor("")
	return m
}

func tickCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m model) Init() tea.Cmd {
	return tickCmd()
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tickMsg:
		selectedID := m.selectedAgentID()
		agents, _ := listAgents(m.db)
		m.agents = agents
		m.syncCursor(selectedID)

		cmds := []tea.Cmd{tickCmd()}
		if cmd := m.groupingRefreshCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)
	case groupingMsg:
		if msg.agentSetFingerprint != m.groupingPendingAgentSet {
			logGroupingf("dashboard drop: message agent_set=%q pending_agent_set=%q", shortFingerprint(msg.agentSetFingerprint), shortFingerprint(m.groupingPendingAgentSet))
			return m, nil
		}

		m.groupingPending = false
		m.groupingPendingFingerprint = ""
		m.groupingPendingAgentSet = ""

		currentAgentSet := groupingAgentSetFingerprint(m.agents)
		if msg.err != nil || msg.agentSetFingerprint != currentAgentSet {
			if msg.err != nil {
				logGroupingf("dashboard result error: agent_set=%q err=%v", shortFingerprint(msg.agentSetFingerprint), msg.err)
			} else {
				logGroupingf("dashboard stale result: message_agent_set=%q current_agent_set=%q", shortFingerprint(msg.agentSetFingerprint), shortFingerprint(currentAgentSet))
			}
			if cmd := m.groupingRefreshCmd(); cmd != nil {
				return m, cmd
			}
			return m, nil
		}

		selectedID := m.selectedAgentID()
		m.groups = msg.groups
		m.groupingFingerprint = msg.fingerprint
		m.groupingAgentSetFingerprint = msg.agentSetFingerprint
		logGroupingf("dashboard apply: agent_set=%q fingerprint=%q groups=%s", shortFingerprint(msg.agentSetFingerprint), shortFingerprint(msg.fingerprint), describeGroups(msg.groups))
		m.syncCursor(selectedID)
		return m, nil
	case tea.KeyMsg:
		switch {
		case key.Matches(msg, key.NewBinding(key.WithKeys("q", "ctrl+c"))):
			if m.detail {
				m.detail = false
				return m, nil
			}
			return m, tea.Quit
		case key.Matches(msg, key.NewBinding(key.WithKeys("j", "down"))):
			if !m.detail && m.cursor < len(m.orderedAgents())-1 {
				m.cursor++
				m.fixScroll()
			}
		case key.Matches(msg, key.NewBinding(key.WithKeys("k", "up"))):
			if !m.detail && m.cursor > 0 {
				m.cursor--
				m.fixScroll()
			}
		case key.Matches(msg, key.NewBinding(key.WithKeys("enter"))):
			if len(m.orderedAgents()) > 0 {
				m.detail = true
			}
		case key.Matches(msg, key.NewBinding(key.WithKeys("esc"))):
			m.detail = false
		}
	}
	return m, nil
}

func (m model) View() string {
	if m.detail && m.cursor < len(m.orderedAgents()) {
		return m.renderDetail()
	}
	return m.renderList()
}

func (m *model) capacity() int {
	// each agent = 3 lines (line1 + line2 + blank). header=3, footer=3
	n := (m.height - 6) / 3
	if n < 1 {
		n = 1
	}
	return n
}

func (m *model) fixScroll() {
	ordered := m.orderedAgents()
	if len(ordered) == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}

	if m.cursor >= len(ordered) {
		m.cursor = len(ordered) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}

	cap := m.capacity()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+cap {
		m.offset = m.cursor - cap + 1
	}
}

func (m *model) groupingRefreshCmd() tea.Cmd {
	if len(m.agents) == 0 || !shouldInferGroups(m.agents) {
		logGroupingf("dashboard skip: agents=%d pending=%t", len(m.agents), m.groupingPending)
		m.groups = nil
		m.groupingFingerprint = ""
		m.groupingAgentSetFingerprint = ""
		m.groupingPending = false
		m.groupingPendingFingerprint = ""
		m.groupingPendingAgentSet = ""
		m.groupingAttemptFingerprint = ""
		m.groupingAttemptAgentSet = ""
		return nil
	}

	fingerprint := groupingFingerprint(m.agents)
	agentSet := groupingAgentSetFingerprint(m.agents)
	if m.groupingPending && agentSet == m.groupingPendingAgentSet {
		logGroupingf("dashboard skip: pending agent_set=%q", shortFingerprint(agentSet))
		return nil
	}
	if fingerprint == m.groupingFingerprint && agentSet == m.groupingAgentSetFingerprint {
		logGroupingf("dashboard skip: already current fingerprint=%q agent_set=%q", shortFingerprint(fingerprint), shortFingerprint(agentSet))
		return nil
	}
	if agentSet == m.groupingAttemptAgentSet && time.Since(m.groupingLastAttempt) < groupingRetryInterval {
		logGroupingf("dashboard skip: retry backoff agent_set=%q age=%s", shortFingerprint(agentSet), time.Since(m.groupingLastAttempt).Round(time.Second))
		return nil
	}

	m.groupingPending = true
	m.groupingPendingFingerprint = fingerprint
	m.groupingPendingAgentSet = agentSet
	m.groupingAttemptFingerprint = fingerprint
	m.groupingAttemptAgentSet = agentSet
	m.groupingLastAttempt = time.Now()
	logGroupingf("dashboard schedule: agents=%d fingerprint=%q agent_set=%q", len(m.agents), shortFingerprint(fingerprint), shortFingerprint(agentSet))
	return groupingCmd(fingerprint, m.agents)
}

func (m model) groupedAgents() ([]agentGroup, []Agent, bool) {
	if len(m.agents) == 0 {
		return nil, nil, false
	}

	agentByID := make(map[string]Agent, len(m.agents))
	used := make(map[string]bool, len(m.agents))
	for _, a := range m.agents {
		agentByID[a.ID] = a
	}

	var groups []agentGroup
	for _, g := range m.groups {
		var agents []Agent
		for _, agentID := range g.AgentIDs {
			a, ok := agentByID[agentID]
			if !ok || used[agentID] {
				continue
			}
			used[agentID] = true
			agents = append(agents, a)
		}
		if len(agents) > 0 {
			groups = append(groups, agentGroup{
				Title:  normalizeGroupTitle(g.Title),
				Agents: agents,
			})
		}
	}

	var remaining []Agent
	for _, a := range m.agents {
		if !used[a.ID] {
			remaining = append(remaining, a)
		}
	}

	showHeaders := len(groups) > 0
	if len(remaining) > 0 {
		title := ""
		if showHeaders {
			title = "Generic"
		}
		groups = append(groups, agentGroup{Title: title, Agents: remaining})
	}

	var ordered []Agent
	for _, g := range groups {
		ordered = append(ordered, g.Agents...)
	}

	return groups, ordered, showHeaders
}

func (m model) orderedAgents() []Agent {
	_, ordered, _ := m.groupedAgents()
	return ordered
}

func (m model) groupTitleForAgent(agentID string) string {
	groups, _, showHeaders := m.groupedAgents()
	if !showHeaders {
		return ""
	}
	for _, group := range groups {
		for _, a := range group.Agents {
			if a.ID == agentID {
				return displayGroupTitle(group.Title)
			}
		}
	}
	return ""
}

func (m model) selectedAgentID() string {
	ordered := m.orderedAgents()
	if m.cursor < 0 || m.cursor >= len(ordered) {
		return ""
	}
	return ordered[m.cursor].ID
}

func (m *model) syncCursor(selectedID string) {
	ordered := m.orderedAgents()
	if len(ordered) == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}

	if selectedID != "" {
		for i, a := range ordered {
			if a.ID == selectedID {
				m.cursor = i
				m.fixScroll()
				return
			}
		}
	}

	if m.cursor >= len(ordered) {
		m.cursor = len(ordered) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.fixScroll()
}

// ── list view ──────────────────────────────────────────

func (m model) renderList() string {
	var s strings.Builder
	groups, ordered, showHeaders := m.groupedAgents()
	W := m.width

	// margin
	L := 4 // left indent for content
	R := 2 // right margin

	// content width
	cw := W - L - R
	if cw < 40 {
		cw = 40
	}

	rule := lipgloss.NewStyle().Foreground(fg4).Render(strings.Repeat("─", cw))

	// ── header
	s.WriteString("\n")
	s.WriteString(pad(L))
	s.WriteString(lipgloss.NewStyle().Foreground(fg0).Bold(true).Render("c-sweet"))

	if len(ordered) > 0 {
		// count by state
		counts := map[string]int{}
		for _, a := range ordered {
			counts[a.State]++
		}

		s.WriteString(lipgloss.NewStyle().Foreground(fg3).Render(
			fmt.Sprintf("  %d sessions", len(ordered))))

		var bits []string
		if n := counts["active"]; n > 0 {
			bits = append(bits, lipgloss.NewStyle().Foreground(dotGreen).Render(fmt.Sprintf("%d active", n)))
		}
		if n := counts["idle"]; n > 0 {
			bits = append(bits, lipgloss.NewStyle().Foreground(dotYellow).Render(fmt.Sprintf("%d idle", n)))
		}
		if n := counts["blocked"]; n > 0 {
			bits = append(bits, lipgloss.NewStyle().Foreground(dotRed).Render(fmt.Sprintf("%d blocked", n)))
		}
		if n := counts["done"]; n > 0 {
			bits = append(bits, lipgloss.NewStyle().Foreground(fg3).Render(fmt.Sprintf("%d done", n)))
		}
		if n := counts["errored"]; n > 0 {
			bits = append(bits, lipgloss.NewStyle().Foreground(dotRed).Render(fmt.Sprintf("%d errored", n)))
		}
		if len(bits) > 0 {
			s.WriteString(lipgloss.NewStyle().Foreground(fg4).Render("  ·  "))
			s.WriteString(strings.Join(bits, lipgloss.NewStyle().Foreground(fg4).Render("  ")))
		}
	}
	s.WriteString("\n")
	s.WriteString(pad(L) + rule + "\n")

	if len(ordered) == 0 {
		s.WriteString("\n")
		s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg2).Italic(true).Render("no agents") + "\n")
		s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg3).Render("sessions are discovered automatically") + "\n")
		return s.String()
	}

	s.WriteString("\n")
	if m.groupingPending {
		s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg4).Render("grouping sessions into workstreams...") + "\n\n")
	}

	cap := m.capacity()
	end := m.offset + cap
	if end > len(ordered) {
		end = len(ordered)
	}

	if m.offset > 0 {
		s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg3).Render(
			fmt.Sprintf("↑ %d more", m.offset)) + "\n")
	}

	visible := make(map[string]bool, end-m.offset)
	for _, a := range ordered[m.offset:end] {
		visible[a.ID] = true
	}

	firstGroup := true
	selectedID := m.selectedAgentID()
	for _, group := range groups {
		var visibleAgents []Agent
		for _, a := range group.Agents {
			if visible[a.ID] {
				visibleAgents = append(visibleAgents, a)
			}
		}
		if len(visibleAgents) == 0 {
			continue
		}

		if !firstGroup {
			s.WriteString("\n")
		}
		if showHeaders {
			s.WriteString(pad(L) + renderGroupHeader(group.Title, len(group.Agents), cw) + "\n\n")
		}

		for i, a := range visibleAgents {
			s.WriteString(pad(L) + renderAgentRow(a, a.ID == selectedID, cw) + "\n")
			if i < len(visibleAgents)-1 {
				s.WriteString("\n")
			}
		}

		firstGroup = false
	}

	below := len(ordered) - end
	if below > 0 {
		s.WriteString("\n")
		s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg3).Render(
			fmt.Sprintf("↓ %d more", below)) + "\n")
	}

	// ── footer
	s.WriteString("\n")
	s.WriteString(pad(L) + rule + "\n")
	s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg4).Render("↑↓  navigate    ↵  detail + provenance    q  quit") + "\n")

	return s.String()
}

func renderGroupHeader(title string, count, width int) string {
	label := displayGroupTitle(title)
	if label == "" {
		label = "Sessions"
	}
	countLabel := fmt.Sprintf(" %d", count)
	ruleLen := max(width-len(label)-len(countLabel)-1, 8)
	return lipgloss.NewStyle().Foreground(fg2).Bold(true).Render(label) +
		lipgloss.NewStyle().Foreground(fg4).Render(countLabel) +
		" " +
		lipgloss.NewStyle().Foreground(fg4).Render(strings.Repeat("─", ruleLen))
}

func renderAgentRow(a Agent, selected bool, width int) string {
	provider, _, _ := strings.Cut(a.Name, "/")
	if provider == "" {
		provider = a.Command
	}

	shortPath := shortCWD(a.CWD)
	pathParent, pathProject := splitPath(shortPath)
	ago := fmtAgo(a.UpdatedAt)

	summary := capitalize(a.Summary)
	if summary == "" {
		summary = "…"
	}

	var line1 strings.Builder
	if selected {
		line1.WriteString(lipgloss.NewStyle().Foreground(accent).Bold(true).Render("▸ "))
	} else {
		line1.WriteString("  ")
	}

	line1.WriteString(dot(a.State))
	line1.WriteString(" ")

	summaryMaxW := width - 2 - 2 - len(ago) - 2
	if summaryMaxW < 10 {
		summaryMaxW = 10
	}
	truncSummary := truncate(summary, summaryMaxW)
	if selected {
		line1.WriteString(lipgloss.NewStyle().Foreground(fg0).Bold(true).Render(truncSummary))
	} else if a.Summary == "" {
		line1.WriteString(lipgloss.NewStyle().Foreground(fg4).Italic(true).Render(truncSummary))
	} else {
		line1.WriteString(lipgloss.NewStyle().Foreground(fg0).Render(truncSummary))
	}

	usedW := 2 + 2 + len(truncSummary)
	gap := width - usedW - len(ago)
	if gap < 2 {
		gap = 2
	}
	line1.WriteString(strings.Repeat(" ", gap))
	line1.WriteString(lipgloss.NewStyle().Foreground(fg3).Render(ago))

	var line2 strings.Builder
	line2.WriteString("    ")
	line2.WriteString(lipgloss.NewStyle().Foreground(fg4).Render("("))
	if pathParent != "" {
		line2.WriteString(lipgloss.NewStyle().Foreground(fg3).Render(pathParent + "/"))
	}
	line2.WriteString(lipgloss.NewStyle().Foreground(accent).Render(pathProject))
	line2.WriteString(lipgloss.NewStyle().Foreground(fg4).Render(")"))
	line2.WriteString("  ")
	line2.WriteString(lipgloss.NewStyle().Foreground(fg3).Render(provider))
	if a.State != "active" {
		line2.WriteString(lipgloss.NewStyle().Foreground(fg4).Render(" · "))
		line2.WriteString(stateLabel(a.State))
	}

	return line1.String() + "\n" + line2.String()
}

func displayGroupTitle(title string) string {
	title = normalizeGroupTitle(title)
	if title == "" {
		return ""
	}

	title = strings.NewReplacer("-", " ", "_", " ").Replace(title)
	parts := strings.Fields(title)
	for i, part := range parts {
		lower := strings.ToLower(part)
		switch lower {
		case "ui":
			parts[i] = "UI"
		case "api":
			parts[i] = "API"
		case "llm":
			parts[i] = "LLM"
		default:
			parts[i] = strings.ToUpper(part[:1]) + strings.ToLower(part[1:])
		}
	}
	return strings.Join(parts, " ")
}

// ── detail view ────────────────────────────────────────

func (m model) renderDetail() string {
	a := m.orderedAgents()[m.cursor]
	var s strings.Builder

	L := 4
	R := 2
	cw := m.width - L - R
	if cw > 140 {
		cw = 140
	}
	if cw < 56 {
		cw = 56
	}

	provider, name, _ := strings.Cut(a.Name, "/")
	if name == "" {
		name = a.Name
		provider = ""
	}

	s.WriteString("\n")
	s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg3).Render("← esc") + "\n")
	s.WriteString("\n")

	s.WriteString(pad(L))
	s.WriteString(dot(a.State) + " ")
	if provider != "" {
		s.WriteString(lipgloss.NewStyle().Foreground(fg3).Render(provider))
		s.WriteString(lipgloss.NewStyle().Foreground(fg4).Render(" › "))
	}
	s.WriteString(lipgloss.NewStyle().Foreground(fg0).Bold(true).Render(name))
	s.WriteString("  ")
	s.WriteString(stateLabel(a.State))
	s.WriteString("\n\n")

	headline := a.Summary
	if headline == "" {
		headline = "awaiting first summary"
	}
	for _, line := range wrapText(headline, cw) {
		s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg0).Bold(true).Render(line) + "\n")
	}
	s.WriteString("\n")

	var metaBits []string
	if groupTitle := m.groupTitleForAgent(a.ID); groupTitle != "" {
		metaBits = append(metaBits, "workstream "+groupTitle)
	}
	if a.Task != "" {
		metaBits = append(metaBits, "task "+a.Task)
	}
	if a.Progress != "" {
		metaBits = append(metaBits, "progress "+a.Progress)
	}
	metaBits = append(metaBits, "updated "+fmtAgo(a.UpdatedAt), "started "+fmtAgo(a.StartedAt))
	s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg3).Render(strings.Join(metaBits, "  •  ")) + "\n")
	s.WriteString("\n")

	events, _ := getRecentEvents(m.db, a.ID, 8)
	provenance := buildProvenanceInfo(m.db, a, provider, events)

	overview := renderOverviewBody(a, cw)
	if overview != "" {
		s.WriteString(pad(L) + renderSection(cw, "Overview", overview) + "\n\n")
	}

	if cw >= 108 {
		leftW := (cw - 3) / 2
		rightW := cw - 3 - leftW
		left := renderSection(leftW, "Provenance", renderProvenanceBody(a, provider, provenance, leftW))
		right := renderSection(rightW, "Session", renderSessionBody(a, provider, rightW))
		s.WriteString(pad(L) + lipgloss.JoinHorizontal(lipgloss.Top, left, "   ", right) + "\n\n")
	} else {
		s.WriteString(pad(L) + renderSection(cw, "Provenance", renderProvenanceBody(a, provider, provenance, cw)) + "\n\n")
		s.WriteString(pad(L) + renderSection(cw, "Session", renderSessionBody(a, provider, cw)) + "\n\n")
	}

	eventsTitle := "Recent Activity"
	if len(events) > 0 {
		eventsTitle = fmt.Sprintf("Recent Activity  %d", len(events))
	}
	s.WriteString(pad(L) + renderSection(cw, eventsTitle, renderEventsBody(events, cw)) + "\n")

	if len(a.ChangedFiles) > 0 {
		s.WriteString("\n")
		s.WriteString(pad(L) + renderSection(cw, fmt.Sprintf("Changed Files  %d", len(a.ChangedFiles)), renderFilesBody(a, cw)) + "\n")
	}

	s.WriteString("\n")
	s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg4).Render(strings.Repeat("─", cw)) + "\n")
	s.WriteString(pad(L) + lipgloss.NewStyle().Foreground(fg4).Render("esc  back    q  quit") + "\n")

	return s.String()
}

func renderSection(width int, title, body string) string {
	if body == "" {
		body = lipgloss.NewStyle().Foreground(fg4).Italic(true).Render("—")
	}
	ruleLen := max(width-len(title)-1, 8)
	head := lipgloss.NewStyle().Foreground(fg3).Bold(true).Render(title)
	rule := lipgloss.NewStyle().Foreground(fg4).Render(strings.Repeat("─", ruleLen))
	return head + " " + rule + "\n\n" + body
}

func renderOverviewBody(a Agent, width int) string {
	inner := max(width-4, 24)
	var body strings.Builder

	if a.Detail != "" {
		for _, line := range wrapText(a.Detail, inner) {
			body.WriteString(lipgloss.NewStyle().Foreground(fg2).Render(line) + "\n")
		}
	}

	if a.Blocker != "" {
		if body.Len() > 0 {
			body.WriteString("\n")
		}
		for _, line := range wrapText("Blocked: "+a.Blocker, inner) {
			body.WriteString(lipgloss.NewStyle().Foreground(dotRed).Render(line) + "\n")
		}
	}

	return strings.TrimRight(body.String(), "\n")
}

func renderProvenanceBody(a Agent, provider string, info provenanceInfo, width int) string {
	inner := max(width-4, 24)
	keyWidth := 9
	if inner < 34 {
		keyWidth = 7
	}

	var body strings.Builder
	writeKV := func(key, value string) {
		if value == "" {
			return
		}
		valueWidth := max(inner-keyWidth-2, 16)
		lines := wrapText(value, valueWidth)
		for i, line := range lines {
			if i == 0 {
				body.WriteString(
					lipgloss.NewStyle().Foreground(fg3).Width(keyWidth).Render(key) +
						"  " +
						lipgloss.NewStyle().Foreground(fg2).Render(line) +
						"\n",
				)
			} else {
				body.WriteString(strings.Repeat(" ", keyWidth+2) + lipgloss.NewStyle().Foreground(fg2).Render(line) + "\n")
			}
		}
	}

	writeKV("source", info.source)
	writeKV("signals", info.signals)
	writeKV("summary", info.summary)
	writeKV("provider", providerOrCommand(provider, a.Command))
	writeKV("transcript", info.transcript)

	return strings.TrimRight(body.String(), "\n")
}

func renderSessionBody(a Agent, provider string, width int) string {
	inner := max(width-4, 24)
	keyWidth := 9
	if inner < 34 {
		keyWidth = 7
	}

	var body strings.Builder
	writeKV := func(key, value string) {
		if value == "" {
			return
		}
		valueWidth := max(inner-keyWidth-2, 16)
		lines := wrapText(value, valueWidth)
		for i, line := range lines {
			if i == 0 {
				body.WriteString(
					lipgloss.NewStyle().Foreground(fg3).Width(keyWidth).Render(key) +
						"  " +
						lipgloss.NewStyle().Foreground(fg2).Render(line) +
						"\n",
				)
			} else {
				body.WriteString(strings.Repeat(" ", keyWidth+2) + lipgloss.NewStyle().Foreground(fg2).Render(line) + "\n")
			}
		}
	}

	writeKV("state", a.State)
	writeKV("progress", a.Progress)
	writeKV("updated", fmtAgo(a.UpdatedAt))
	writeKV("heartbeat", fmtAgo(a.HeartbeatAt))
	writeKV("started", fmtAgo(a.StartedAt))
	writeKV("provider", providerOrCommand(provider, a.Command))
	writeKV("pid", fmt.Sprintf("%d", a.PID))
	writeKV("session", a.ID)
	writeKV("command", a.Command)
	writeKV("dir", a.CWD)

	return strings.TrimRight(body.String(), "\n")
}

func renderFilesBody(a Agent, width int) string {
	if len(a.ChangedFiles) == 0 {
		return ""
	}

	inner := max(width-4, 24)
	maxFiles := 12
	if len(a.ChangedFiles) < maxFiles {
		maxFiles = len(a.ChangedFiles)
	}

	var body strings.Builder
	for _, path := range a.ChangedFiles[:maxFiles] {
		rel := formatFilePath(a.CWD, path)
		for i, line := range wrapText(rel, inner-2) {
			prefix := "• "
			if i > 0 {
				prefix = "  "
			}
			body.WriteString(lipgloss.NewStyle().Foreground(fg2).Render(prefix+line) + "\n")
		}
	}

	if len(a.ChangedFiles) > maxFiles {
		body.WriteString("\n" + lipgloss.NewStyle().Foreground(fg4).Render(fmt.Sprintf("+%d more", len(a.ChangedFiles)-maxFiles)))
	}

	return strings.TrimRight(body.String(), "\n")
}

func renderEventsBody(events []Event, width int) string {
	if len(events) == 0 {
		return lipgloss.NewStyle().Foreground(fg4).Italic(true).Render("No recent events.")
	}

	inner := max(width-4, 24)
	timeWidth := 5
	kindWidth := 10

	var body strings.Builder
	for idx, e := range events {
		kind, summary, color := summarizeEvent(e)
		textWidth := max(inner-timeWidth-kindWidth-4, 12)
		lines := wrapText(summary, textWidth)
		if len(lines) == 0 {
			lines = []string{"—"}
		}
		for i, line := range lines {
			if i == 0 {
				body.WriteString(
					lipgloss.NewStyle().Foreground(fg3).Width(timeWidth).Align(lipgloss.Right).Render(fmtAgo(e.Time)) +
						"  " +
						lipgloss.NewStyle().Foreground(accent).Width(kindWidth).Render(kind) +
						"  " +
						lipgloss.NewStyle().Foreground(color).Render(line) +
						"\n",
				)
			} else {
				body.WriteString(strings.Repeat(" ", timeWidth+2+kindWidth+2) + lipgloss.NewStyle().Foreground(color).Render(line) + "\n")
			}
		}
		if idx < len(events)-1 {
			body.WriteString("\n")
		}
	}

	return strings.TrimRight(body.String(), "\n")
}

func summarizeEvent(e Event) (string, string, lipgloss.Color) {
	switch e.Kind {
	case "llm_summary":
		var summary SummaryResponse
		if err := json.Unmarshal([]byte(e.Data), &summary); err == nil {
			switch {
			case summary.Summary != "" && summary.Detail != "":
				return "summary", summary.Summary + " — " + summary.Detail, fg2
			case summary.Summary != "":
				return "summary", summary.Summary, fg2
			case summary.Detail != "":
				return "summary", summary.Detail, fg2
			}
		}
		return "summary", firstLine(e.Data), fg2
	case "inference_error":
		return "error", firstLine(e.Data), dotRed
	case "transcript_path":
		if e.Data == "" {
			return "source", "transcript attached", fg3
		}
		return "source", filepath.Base(e.Data), fg3
	default:
		return truncate(e.Kind, 11), firstLine(e.Data), fg2
	}
}

func buildProvenanceInfo(db *sql.DB, a Agent, provider string, events []Event) provenanceInfo {
	info := provenanceInfo{
		source:  "launched via csweet PTY wrapper",
		signals: "PTY output, file watcher, process liveness",
		summary: "local only",
	}

	providerName := providerOrCommand(provider, a.Command)
	transcriptEvent, err := getLatestEventByKind(db, a.ID, "transcript_path")
	if err == nil && transcriptEvent != nil {
		info.transcript = abbreviateHomePath(transcriptEvent.Data)
		info.signals = "transcript tail, process liveness"
		switch providerName {
		case "claude":
			info.source = "discovered from ~/.claude session files"
		case "codex":
			info.source = "discovered from ~/.codex session files"
		default:
			info.source = "discovered from local transcript metadata"
		}
	}

	if hasEventKind(events, "inference_error") {
		info.summary = "OpenRouter attempt errored"
	} else if a.Summary != "" || a.Detail != "" || hasEventKind(events, "llm_summary") {
		info.summary = fmt.Sprintf("OpenRouter summary via %s", defaultModel)
	} else if os.Getenv("OPENROUTER_API_KEY") != "" {
		info.summary = fmt.Sprintf("OpenRouter enabled (%s)", defaultModel)
	}

	return info
}

func hasEventKind(events []Event, kind string) bool {
	for _, e := range events {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

func providerOrCommand(provider, command string) string {
	if provider != "" {
		return provider
	}
	return command
}

func formatFilePath(cwd, path string) string {
	if cwd == "" || path == "" {
		return path
	}
	if rel, err := filepath.Rel(cwd, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

func abbreviateHomePath(path string) string {
	if path == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

// ── helpers ────────────────────────────────────────────

func pad(n int) string { return strings.Repeat(" ", n) }

func fmtAgo(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func truncate(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "…"
}

func wrapText(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	words := strings.Fields(s)
	var lines []string
	var cur string
	for _, w := range words {
		if cur == "" {
			cur = w
		} else if len(cur)+1+len(w) <= width {
			cur += " " + w
		} else {
			lines = append(lines, cur)
			cur = w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// timeAgo is kept for status.go compatibility
func timeAgo(t time.Time) string { return fmtAgo(t) }

// shortCWD returns the last 1-2 path components of a CWD.
func shortCWD(cwd string) string {
	cwd = filepath.Clean(cwd)
	parts := strings.Split(cwd, string(filepath.Separator))
	// skip empty parts from leading /
	var clean []string
	for _, p := range parts {
		if p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return cwd
	}
	if len(clean) == 1 {
		return clean[0]
	}
	return clean[len(clean)-2] + "/" + clean[len(clean)-1]
}

// splitPath splits "parent/project" into ("parent", "project").
// If no slash, returns ("", path).
func splitPath(path string) (string, string) {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[:i], path[i+1:]
	}
	return "", path
}

// capitalize uppercases the first letter of a string.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 32
	}
	return string(r)
}

// ── entry point ────────────────────────────────────────

func runDashboard() {
	db, err := openStore()
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer db.Close()

	cleanStaleAgents(db)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runDiscoveryLoop(ctx, db)

	p := tea.NewProgram(newModel(db), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		log.Fatalf("tui: %v", err)
	}
}
