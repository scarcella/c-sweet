package main

import "testing"

func TestGroupedAgentsUsesTaskThenRepo(t *testing.T) {
	m := model{
		agents: []Agent{
			{ID: "a1", Task: "AUTH-142", CWD: "/tmp/repo-a"},
			{ID: "a2", Task: "AUTH-142", CWD: "/tmp/repo-b"},
			{ID: "a3", CWD: "/tmp/repo-b"},
			{ID: "a4", CWD: "/tmp/repo-c"},
		},
	}

	groups, ordered, showHeaders := m.groupedAgents()
	if !showHeaders {
		t.Fatalf("showHeaders = false, want true")
	}
	if len(groups) != 3 {
		t.Fatalf("group count = %d, want 3", len(groups))
	}

	wantTitles := []string{"Task: AUTH-142", "Repo: repo-b", "Repo: repo-c"}
	for i, want := range wantTitles {
		if groups[i].Title != want {
			t.Fatalf("group[%d].Title = %q, want %q", i, groups[i].Title, want)
		}
	}

	wantOrder := []string{"a1", "a2", "a3", "a4"}
	for i, want := range wantOrder {
		if ordered[i].ID != want {
			t.Fatalf("ordered[%d].ID = %q, want %q", i, ordered[i].ID, want)
		}
	}
}

func TestGroupedAgentsHidesHeadersWhenSingleGroup(t *testing.T) {
	m := model{
		agents: []Agent{
			{ID: "a1", CWD: "/tmp/repo-a"},
			{ID: "a2", CWD: "/tmp/repo-a"},
		},
	}

	_, _, showHeaders := m.groupedAgents()
	if showHeaders {
		t.Fatalf("showHeaders = true, want false")
	}
	if got := m.groupTitleForAgent("a1"); got != "" {
		t.Fatalf("groupTitleForAgent = %q, want empty", got)
	}
}
