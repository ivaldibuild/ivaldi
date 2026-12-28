package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/sessionapi"
)

type tools struct {
	api    *controlPlane
	logger logging.Logger
}

type noInput struct{}

type criterionInput struct {
	CriterionID string `json:"criterion_id" jsonschema:"The acceptance criterion's ID, from get_work_item."`
	sessionapi.CriterionProposal
}

// register adds each tool. All of them are operations of the calling Session
// at the control plane, which decides whether the call is allowed.
func (t *tools) register(server *mcp.Server) {
	yes, no := true, false
	add(t, server, &mcp.Tool{
		Name:        sessionapi.ToolGetWorkItem,
		Description: "Read the Work Item you are working on, with its acceptance criteria, their IDs, and whether each is met.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no},
	}, http.MethodGet, func(noInput) (string, any) { return "/work-item", nil })

	add(t, server, &mcp.Tool{
		Name:        sessionapi.ToolUpdatePlan,
		Description: "Report your plan and how far you have come, so that people can follow your work. Call it when you have a plan, and again whenever it changes.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &no},
	}, http.MethodPut, func(in sessionapi.Plan) (string, any) { return "/plan", in })

	add(t, server, &mcp.Tool{
		Name:        sessionapi.ToolProposeCriterionMet,
		Description: "Propose that an acceptance criterion is met, with your evidence. A person confirms it.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &no},
	}, http.MethodPost, func(in criterionInput) (string, any) {
		return "/criteria/" + url.PathEscape(in.CriterionID) + "/proposals", in.CriterionProposal
	})

	add(t, server, &mcp.Tool{
		Name: sessionapi.ToolOpenPullRequest,
		Description: "Open a pull request from your branch and put the Work Item in review. Commit your work and run `git push origin HEAD` first. " +
			"If your branch already has an open pull request, this returns it and records the commits you pushed since.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &yes},
	}, http.MethodPost, func(in sessionapi.PullRequestInput) (string, any) { return "/pull-requests", in })

	add(t, server, &mcp.Tool{
		Name: sessionapi.ToolAskQuestion,
		Description: "Ask the people you work for one question, and stop until they answer. It can take them hours, so ask only when you cannot go on without the answer, " +
			"and look in the Work Item and the code first. After calling this, end your turn: the answer arrives as your next message.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no},
	}, http.MethodPost, func(in sessionapi.QuestionInput) (string, any) { return "/questions", in })
}

// add registers a tool that calls one operation under /v1/sessions/{id}.
// request returns the operation's path there and its body.
func add[In any](t *tools, server *mcp.Server, tool *mcp.Tool, method string, request func(In) (string, any)) {
	mcp.AddTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		httplog.Annotate(ctx, logging.F("tool", tool.Name))
		s, err := sessionOf(req)
		if err != nil {
			return nil, nil, err
		}
		path, body := request(in)
		data, err := t.api.call(ctx, s.token, method, "/v1/sessions/"+url.PathEscape(s.id)+path, body)
		if err != nil {
			return nil, nil, t.explain(tool.Name, s, err)
		}
		return nil, json.RawMessage(data), nil
	})
}

// explain logs why a call failed, and returns what the model is told: the
// control plane's own reason, but not the details of an outage.
func (t *tools) explain(call string, s session, err error) error {
	var refused *refusal
	if errors.As(err, &refused) || errors.Is(err, errSessionRefused) {
		t.logger.Info("a Session's tool call was refused",
			logging.F("call", call), logging.F("session_id", s.id), logging.F("reason", err.Error()))
		return err
	}
	t.logger.Error("a Session's tool call failed",
		logging.F("call", call), logging.F("session_id", s.id), logging.F("error", err.Error()))
	return errUnavailable
}
