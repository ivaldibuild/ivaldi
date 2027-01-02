package versioncontrol

import "github.com/ivaldibuild/ivaldi/pkg/vcs"

// Repository returns a Source's repository as its provider's client names it.
// conn is the Source's Connection, whose Endpoint says where to ask.
func (s *Source) Repository(conn *Connection) vcs.Repository {
	return vcs.Repository{
		Provider:      conn.Provider(),
		HostURL:       conn.HostURL(),
		ExternalID:    s.ExternalRepositoryID(),
		FullName:      s.FullName(),
		DefaultBranch: s.DefaultBranch(),
	}
}
