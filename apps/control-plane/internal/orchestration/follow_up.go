package orchestration

// ContinuedPullRequest is an open pull request that a Session works on
// further, instead of opening one of its own.
type ContinuedPullRequest struct {
	SourceID string `json:"source_id"`
	Number   int    `json:"number"`
	URL      string `json:"url"`
	Branch   string `json:"branch"`
	Base     string `json:"base"`
}

// FollowUp is what a Session started by a comment has beyond one that a person
// starts in Ivaldi.
type FollowUp struct {
	Continues  []ContinuedPullRequest
	Background string
	CommentURL string
}

// Continued returns the pull request the Session continues in a Source, or nil.
func (s *Session) Continued(sourceID string) *ContinuedPullRequest {
	for i := range s.Continues {
		if s.Continues[i].SourceID == sourceID {
			return &s.Continues[i]
		}
	}
	return nil
}

// BranchIn returns the branch that the Session works on in a Source.
func (s *Session) BranchIn(sourceID string) string {
	if pr := s.Continued(sourceID); pr != nil {
		return pr.Branch
	}
	return s.Branch
}
