// Package sessionapi is the contract of Ivaldi's own tools: what an agent
// Session may call while it runs. The control plane serves each tool as an
// operation under /v1/sessions/{id}, and the gateway offers them to the
// Session's harness over MCP. Each input is both the operation's request body
// and the tool's arguments.
package sessionapi

import "time"

// The tools' names, which an Agent's configuration lists to allow them.
const (
	ToolGetWorkItem         = "get_work_item"
	ToolUpdatePlan          = "update_plan"
	ToolProposeCriterionMet = "propose_criterion_met"
	ToolOpenPullRequest     = "open_pull_request"
	ToolAskQuestion         = "ask_question"
)

// Plan is what the Session intends to do and how far it has come.
type Plan struct {
	Plan string `json:"plan" minLength:"1" maxLength:"16384" jsonschema:"The whole plan as Markdown, with what is done and what is left. It replaces the previous plan."`
}

// CriterionProposal names the evidence that an acceptance criterion is met.
type CriterionProposal struct {
	Kind      string `json:"kind" enum:"check,commit,pull_request,note" jsonschema:"What the evidence is: check, commit, pull_request or note."`
	Reference string `json:"reference" minLength:"1" maxLength:"4096" jsonschema:"The evidence: the command you ran and its result, a commit SHA, a pull request's URL, or a note."`
}

// QuestionInput is what the Session asks a person. Its answer may be any text,
// whether or not it offers choices.
type QuestionInput struct {
	Question string   `json:"question" minLength:"1" maxLength:"4096" jsonschema:"The question as Markdown, with what the person needs to know to answer it without reading your work. Give answers to choose from in choices, not here."`
	Choices  []string `json:"choices,omitempty" maxItems:"6" jsonschema:"Set this whenever you suggest answers: up to 6, each at most 200 characters, which the person sees as buttons. They can also answer in their own words."`
}

// QuestionAsked tells the harness what to do while a person answers.
type QuestionAsked struct {
	QuestionID string    `json:"question_id"`
	AnswerBy   time.Time `json:"answer_by"`
	Next       string    `json:"next"`
}

// PullRequestInput describes the pull request to open from the Session's
// branch.
type PullRequestInput struct {
	Repository string `json:"repository,omitempty" maxLength:"255" jsonschema:"The repository, such as acme/checkout. Leave it out when you have only one."`
	Title      string `json:"title" minLength:"1" maxLength:"256" jsonschema:"The pull request's title."`
	Body       string `json:"body,omitempty" maxLength:"32768" jsonschema:"The pull request's description as Markdown: what changed, why, and how you checked it."`
}

// PullRequest is an open pull request and the Change that records its
// commits.
type PullRequest struct {
	URL      string `json:"url"`
	Number   int    `json:"number"`
	Base     string `json:"base"`
	SourceID string `json:"source_id"`
	ChangeID string `json:"change_id"`
	// Commits are the ones this call recorded. A repeated call records only
	// those pushed since.
	Commits []string `json:"commits"`
}
