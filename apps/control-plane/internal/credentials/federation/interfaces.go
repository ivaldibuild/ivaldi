package federation

// Issuer signs the JWTs grants carry.
type Issuer interface {
	// URL is the issuer: the control plane's external URL and Path.
	URL() string
	// Issue signs a JWT for one Deployment.
	Issue(g Grant) (Token, error)
	// IssueForWorker signs a JWT for one worker.
	IssueForWorker(g WorkerGrant) (Token, error)
}
