package orchestration

import "fmt"

// failures says why a Session failed, in the words of the web app's Session
// page (session-words.ts), which also says what to do about it.
var failures = map[string]string{
	InvalidSpec:                     "The Session could not be handed to a worker.",
	"harness_failed":                "The Agent's harness stopped with an error, or the model did not answer.",
	"limit_reached":                 "The Agent reached its turn or cost limit.",
	"push_failed":                   "The Agent finished, but its commits could not be pushed.",
	"unsupported_mode":              "The worker is too old to run a Session that waits for its plan to be approved.",
	"unsupported_harness":           "The worker doesn't have the Agent's harness.",
	"worker_stopped":                "The worker running it was shut down.",
	"credentials_failed":            "The worker couldn't get the Session's credentials.",
	"repository_permission_missing": "Ivaldi's GitHub App lacks a permission it needs on the repository.",
	"clone_failed":                  "A repository couldn't be cloned, or none has the branch it was told to start from.",
	"setup_failed":                  "One of the Sandbox Profile's setup commands failed.",
	"model_credential_missing":      "The worker doesn't have the model credential the Agent names.",
	"sandbox_failed":                "The sandbox couldn't be created.",
	"sandbox_key_refused":           "The sandbox provider refused the worker's key.",
	"sandbox_lost":                  "The worker lost its connection to the sandbox.",
	"runner_lost":                   "The worker running it stopped answering.",
	"timed_out":                     "It ran for as long as the Sandbox Profile allows.",
	"unanswered":                    "Nobody answered the Agent's question in time.",
	"plan_not_approved":             "Nobody approved the Agent's plan in time.",
}

// FailureText is why a Session failed, in words. A reason this version
// doesn't know is shown as it is.
func FailureText(reason string) string {
	if text, ok := failures[reason]; ok {
		return text
	}
	return fmt.Sprintf("The worker reported %q.", reason)
}
