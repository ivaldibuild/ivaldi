package orchestration

import (
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

// AgentConfig is how an Agent runs: its prompt, harness, model, tools and limits.
// The IAM Agent ID keys the configuration (ADR 0007).
type AgentConfig struct {
	aggregate.Events
	organizationID string
	agentID        string
	run            RunConfig
	systemPrompt   string
	createdAt      time.Time
	updatedAt      time.Time
}

// AgentConfigSnapshot is an AgentConfig's state, for repositories, audit
// records, and events. Its JSON form is part of the AgentConfig events'
// contract.
type AgentConfigSnapshot struct {
	RunConfig
	OrganizationID string    `json:"organization_id"`
	AgentID        string    `json:"agent_id"`
	SystemPrompt   string    `json:"system_prompt"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// NewAgentConfigProps describes an AgentConfig. A new one leaves the
// timestamps nil; a repository loading a stored one sets them.
type NewAgentConfigProps struct {
	RunConfig
	OrganizationID string
	AgentID        string
	SystemPrompt   string
	CreatedAt      *time.Time
	UpdatedAt      *time.Time
}

// NewAgentConfig returns an AgentConfig.
func NewAgentConfig(props NewAgentConfigProps) (*AgentConfig, error) {
	if !id.Valid(iam.Organization{}.Prefix(), props.OrganizationID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not an organization ID", props.OrganizationID))
	}
	if !id.Valid(iam.Agent{}.Prefix(), props.AgentID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a principal ID", props.AgentID))
	}
	if err := validateSystemPrompt(props.SystemPrompt); err != nil {
		return nil, err
	}
	if props.Harness == "" {
		props.Harness = "opencode"
	}
	if err := props.RunConfig.validate(); err != nil {
		return nil, err
	}
	props.Tools = append([]string{}, props.Tools...)
	now := clock.Now()
	c := &AgentConfig{
		organizationID: props.OrganizationID,
		agentID:        props.AgentID,
		run:            props.RunConfig,
		systemPrompt:   props.SystemPrompt,
		createdAt:      timeOr(props.CreatedAt, now),
		updatedAt:      timeOr(props.UpdatedAt, now),
	}
	// An AgentConfig has no ID of its own; a stored one has a creation time.
	if props.CreatedAt == nil {
		c.RecordEvent(AgentConfigCreated{c.Snapshot()})
	}
	return c, nil
}

func validateSystemPrompt(prompt string) error {
	if len(prompt) > maxSystemPromptLength {
		return NewErrInvalidInput(fmt.Sprintf("system prompt must be at most %d bytes", maxSystemPromptLength))
	}
	return nil
}

func timeOr(t *time.Time, fallback time.Time) time.Time {
	if t == nil {
		return fallback
	}
	return *t
}

func (c *AgentConfig) OrganizationID() string { return c.organizationID }
func (c *AgentConfig) AgentID() string        { return c.agentID }
func (c *AgentConfig) SystemPrompt() string   { return c.systemPrompt }
func (c *AgentConfig) CreatedAt() time.Time   { return c.createdAt }
func (c *AgentConfig) UpdatedAt() time.Time   { return c.updatedAt }

// SetSystemPrompt replaces the Agent's instructions; "" clears them.
func (c *AgentConfig) SetSystemPrompt(prompt string) error {
	_, err := c.Update(prompt, c.run)
	return err
}

func (c *AgentConfig) Update(prompt string, run RunConfig) (bool, error) {
	if err := run.validate(); err != nil {
		return false, err
	}
	if err := validateSystemPrompt(prompt); err != nil {
		return false, err
	}
	if prompt == c.systemPrompt && c.run.Harness == run.Harness && c.run.Model == run.Model &&
		c.run.ClaudeSubscription == run.ClaudeSubscription && c.run.ModelCredential == run.ModelCredential && slices.Equal(c.run.Tools, run.Tools) &&
		c.run.MaxTurns == run.MaxTurns && c.run.MaxCost == run.MaxCost {
		return false, nil
	}
	run.Tools = append([]string{}, run.Tools...)
	c.run = run
	c.systemPrompt = prompt
	c.updatedAt = clock.Now()
	c.RecordEvent(AgentConfigUpdated{c.Snapshot()})
	return true, nil
}

func (c *AgentConfig) Snapshot() AgentConfigSnapshot {
	run := c.run
	run.Tools = slices.Clone(run.Tools)
	return AgentConfigSnapshot{RunConfig: run,
		OrganizationID: c.organizationID,
		AgentID:        c.agentID,
		SystemPrompt:   c.systemPrompt,
		CreatedAt:      c.createdAt,
		UpdatedAt:      c.updatedAt,
	}
}
