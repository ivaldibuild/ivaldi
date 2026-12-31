package orchestration

import (
	"math"
	"slices"
	"strings"
)

// RunConfig is copied into the Session. ModelCredential names a worker-side
// credential. It never holds the credential itself.
type RunConfig struct {
	ClaudeSubscription bool     `json:"claude_subscription,omitempty" doc:"Use only the Session starter's personal Claude subscription"`
	Harness            string   `json:"harness" enum:"opencode,claude-code"`
	Model              string   `json:"model" doc:"The model as provider/model; empty when none is set"`
	ModelCredential    string   `json:"model_credential" doc:"The name of the credential a worker needs to reach the model"`
	Tools              []string `json:"tools" gorm:"serializer:json" doc:"Ivaldi's own tools that the Agent's Sessions may call"`
	MaxTurns           int32    `json:"max_turns" doc:"Turn limit, zero for no limit"`
	MaxCost            float64  `json:"max_cost" doc:"Cost limit in USD, zero for no limit"`
}

// RunOptions distinguishes an omitted limit or tool list from an explicit
// zero or empty list on PATCH.
type RunOptions struct {
	ClaudeSubscription *bool     `json:"claude_subscription,omitempty" doc:"Require a personal subscription for Claude Code"`
	Harness            *string   `json:"harness,omitempty" enum:"opencode,claude-code"`
	Model              *string   `json:"model,omitempty" maxLength:"255"`
	ModelCredential    *string   `json:"model_credential,omitempty" maxLength:"255" doc:"Credential name on the worker"`
	Tools              *[]string `json:"tools,omitempty" maxItems:"128" doc:"Ivaldi's own tools that the Agent's Sessions may call: get_work_item, update_plan, propose_criterion_met, open_pull_request, ask_question"`
	MaxTurns           *int32    `json:"max_turns,omitempty" minimum:"0" doc:"Turn limit, zero for no limit"`
	MaxCost            *float64  `json:"max_cost,omitempty" minimum:"0" doc:"Cost limit in USD, zero for no limit"`
}

func (r RunConfig) With(p RunOptions) RunConfig {
	if p.ClaudeSubscription != nil {
		r.ClaudeSubscription = *p.ClaudeSubscription
	}
	if p.Harness != nil {
		r.Harness = *p.Harness
	}
	if p.Model != nil {
		r.Model = *p.Model
	}
	if p.ModelCredential != nil {
		r.ModelCredential = *p.ModelCredential
	}
	if p.Tools != nil {
		r.Tools = slices.Clone(*p.Tools)
	}
	if p.MaxTurns != nil {
		r.MaxTurns = *p.MaxTurns
	}
	if p.MaxCost != nil {
		r.MaxCost = *p.MaxCost
	}
	return r
}

func (r RunConfig) validate() error {
	if (r.Harness != "opencode" && r.Harness != "claude-code") || len(r.Model) > 255 || len(r.ModelCredential) > 255 ||
		r.MaxTurns < 0 || r.MaxCost < 0 || math.IsNaN(r.MaxCost) || math.IsInf(r.MaxCost, 0) {
		return NewErrInvalidInput("invalid harness, model, credential name or run limit")
	}
	if r.ClaudeSubscription && (r.Harness != "claude-code" || (r.Model != "" && !strings.HasPrefix(r.Model, "anthropic/claude-"))) {
		return NewErrInvalidInput("a personal Claude subscription requires Claude Code and an anthropic/claude- model")
	}
	if r.Harness == "claude-code" {
		if r.Model != "" {
			provider, id, ok := strings.Cut(r.Model, "/")
			if !ok || (provider != "anthropic" && provider != "bedrock") || id == "" || strings.HasPrefix(id, "-") || strings.ContainsAny(id, " /?#\\\t\r\n") {
				return NewErrInvalidInput("Claude Code needs anthropic/model or bedrock/model")
			}
		}
	}
	if len(r.Tools) > 128 {
		return NewErrInvalidInput("too many tools")
	}
	for i, t := range r.Tools {
		if strings.TrimSpace(t) == "" || len(t) > 255 || slices.Contains(r.Tools[:i], t) {
			return NewErrInvalidInput("tools need distinct, nonempty names")
		}
	}
	return nil
}
