package opencode

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
)

// message is one entry of OpenCode's conversation, with the fields of every
// type that the adapter reads.
type message struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Time struct {
		Completed float64 `json:"completed"`
	} `json:"time"`

	// Of assistant messages, each of which is one call to the model.
	Model   modelRef `json:"model"`
	Content []part   `json:"content"`
	Finish  string   `json:"finish"`
	Retry   *struct {
		Error *problem `json:"error"`
	} `json:"retry"`

	// Of assistant and completed compaction messages.
	Cost   float64 `json:"cost"`
	Tokens *tokens `json:"tokens"`

	Status  string   `json:"status"`  // of compaction messages
	Outcome string   `json:"outcome"` // of idle messages, which end a turn
	Error   *problem `json:"error"`
}

type part struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	State struct {
		Status string `json:"status"`
		// Input is a string while the model still writes it, then an object.
		Input   json.RawMessage `json:"input"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Error *problem `json:"error"`
	} `json:"state"`
}

type problem struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (p *problem) String() string {
	if p == nil {
		return "it gave no reason"
	}
	return p.Message
}

type tokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

const (
	typeAssistant  = "assistant"
	typeCompaction = "compaction"
	typeIdle       = "idle"
)

// settled reports that the message will not change again.
func (m *message) settled() bool {
	switch m.Type {
	case typeAssistant:
		return m.Time.Completed > 0
	case typeCompaction:
		return m.Status != "running"
	}
	return true
}

// item is an event with a key that is the same each time its message is read.
type item struct {
	key   string
	event worker.Event
}

// items returns the events for what is final in the message so far. A user's
// messages are left out: the control plane recorded them.
func (m *message) items() []item {
	var found []item
	add := func(key, kind string, body map[string]any) *worker.Event {
		found = append(found, item{m.ID + "/" + key, worker.Event{Kind: kind, Body: body}})
		return &found[len(found)-1].event
	}
	if m.Type == typeAssistant {
		for i, p := range m.Content {
			switch {
			case p.Type == "text":
				// Text is whole once something follows it.
				if (m.settled() || i < len(m.Content)-1) && strings.TrimSpace(p.Text) != "" {
					add("text/"+strconv.Itoa(i), "message", map[string]any{"role": "assistant", "text": p.Text})
				}
			case p.Type == "tool" && p.State.Status != "streaming":
				add("call/"+p.ID, "tool_call", map[string]any{"id": p.ID, "tool": p.Name, "input": p.State.Input})
				if p.State.Status == "completed" || p.State.Status == "error" {
					add("result/"+p.ID, "tool_result", map[string]any{
						"id": p.ID, "tool": p.Name, "output": p.output(), "failed": p.State.Status == "error"})
				}
			}
		}
		if m.Retry != nil && !m.settled() {
			add("retry", "error", map[string]any{"error": "the model did not answer, and OpenCode is retrying: " + m.Retry.Error.String()})
		}
	}
	if m.Tokens != nil && m.settled() {
		event := add("usage", "usage", map[string]any{
			"model":              m.Model.Provider + "/" + m.Model.ID,
			"input_tokens":       m.Tokens.Input,
			"output_tokens":      m.Tokens.Output + m.Tokens.Reasoning,
			"cache_read_tokens":  m.Tokens.Cache.Read,
			"cache_write_tokens": m.Tokens.Cache.Write,
			"cost_usd":           m.Cost,
		})
		event.Usage = &worker.Usage{
			CostUSD:   m.Cost,
			Turn:      m.Type == typeAssistant,
			Continues: m.Type == typeCompaction || m.Finish == "tool-calls",
		}
	}
	return found
}

func (p *part) output() string {
	var texts []string
	for _, content := range p.State.Content {
		if content.Type == "text" {
			texts = append(texts, content.Text)
		}
	}
	if p.State.Error != nil {
		texts = append(texts, p.State.Error.Message)
	}
	return strings.Join(texts, "\n")
}

// text is everything an assistant message says.
func (m *message) text() string {
	var texts []string
	for _, p := range m.Content {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}
