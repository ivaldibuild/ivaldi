// Package bedrock authenticates native Bedrock requests outside the sandbox.
package bedrock

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
)

// Providers caches refreshable AWS sources, never sandbox-supplied values.
type Providers struct {
	mu      sync.Mutex
	sources map[config.ModelCredential]aws.CredentialsProvider
}

func (p *Providers) source(ctx context.Context, c config.ModelCredential) (aws.CredentialsProvider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if source := p.sources[c]; source != nil {
		return source, nil
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(c.Region))
	if err != nil {
		return nil, err
	}
	source := cfg.Credentials
	if c.RoleARN != "" {
		source = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), c.RoleARN))
	}
	if p.sources == nil {
		p.sources = make(map[config.ModelCredential]aws.CredentialsProvider)
	}
	p.sources[c] = source
	return source, nil
}

// Sign is only called with worker-built URLs, after proxy rewriting.
func (p *Providers) Sign(req *http.Request, c config.ModelCredential, body []byte, mask func(...string)) error {
	host := req.URL.Host
	if c.Auth != config.AWSIAM || c.Region == "" || c.Region != c.BedrockRegion() || req.URL.Scheme != "https" ||
		(host != "bedrock-runtime."+c.Region+".amazonaws.com" && host != "bedrock."+c.Region+".amazonaws.com") {
		return fmt.Errorf("invalid Bedrock signing destination")
	}
	source, err := p.source(req.Context(), c)
	if err != nil {
		return err
	}
	creds, err := source.Retrieve(req.Context())
	if err != nil {
		return fmt.Errorf("get worker AWS credentials: %w", err)
	}
	if mask != nil {
		mask(creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	return v4.NewSigner().SignHTTP(req.Context(), creds, req, digest, "bedrock", c.Region, time.Now())
}
