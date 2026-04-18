package main

import (
	"reflect"
	"testing"
)

func TestParseSessionGroupsWrapped(t *testing.T) {
	content := `{
		"groups": [
			{"title": "front-end-redesign", "members": [2, 1]},
			{"title": "generic", "members": [3]}
		]
	}`

	groups, err := parseSessionGroups(content, map[int]string{
		1: "agent-1",
		2: "agent-2",
		3: "agent-3",
	})
	if err != nil {
		t.Fatalf("parseSessionGroups returned error: %v", err)
	}

	want := []SessionGroup{
		{Title: "front-end-redesign", AgentIDs: []string{"agent-2", "agent-1"}},
		{Title: "Generic", AgentIDs: []string{"agent-3"}},
	}
	if !reflect.DeepEqual(groups, want) {
		t.Fatalf("unexpected groups: got %#v want %#v", groups, want)
	}
}

func TestParseSessionGroupsMapAddsGenericLeftovers(t *testing.T) {
	content := `{
		"front-end-redesign": [1],
		"data-scraping": [2]
	}`

	groups, err := parseSessionGroups(content, map[int]string{
		1: "agent-1",
		2: "agent-2",
		3: "agent-3",
	})
	if err != nil {
		t.Fatalf("parseSessionGroups returned error: %v", err)
	}

	want := []SessionGroup{
		{Title: "data-scraping", AgentIDs: []string{"agent-2"}},
		{Title: "front-end-redesign", AgentIDs: []string{"agent-1"}},
		{Title: "Generic", AgentIDs: []string{"agent-3"}},
	}
	if !reflect.DeepEqual(groups, want) {
		t.Fatalf("unexpected groups: got %#v want %#v", groups, want)
	}
}

func TestDisplayGroupTitle(t *testing.T) {
	if got := displayGroupTitle("front-end-redesign"); got != "Front End Redesign" {
		t.Fatalf("displayGroupTitle returned %q", got)
	}
	if got := displayGroupTitle("llm_api"); got != "LLM API" {
		t.Fatalf("displayGroupTitle returned %q", got)
	}
}
