package postgres

import (
	"encoding/json"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
)

type clusterMapper struct{}

func newClusterMapper() *clusterMapper {
	return &clusterMapper{}
}

func (m *clusterMapper) ToPersistence(c *delivery.Cluster) (*clusterEntity, error) {
	s := c.Snapshot()
	capabilities, err := json.Marshal(s.RuntimeAgentCapabilities)
	if err != nil {
		return nil, fmt.Errorf("encode runtime agent capabilities: %w", err)
	}
	var failure []byte
	if s.RuntimeAgentLastFailure != nil {
		failure, err = json.Marshal(s.RuntimeAgentLastFailure)
		if err != nil {
			return nil, fmt.Errorf("encode runtime agent failure: %w", err)
		}
	}
	return &clusterEntity{
		ID:                       s.ID,
		OrganizationID:           s.OrganizationID,
		Slug:                     s.Slug,
		DisplayName:              s.DisplayName,
		Runtime:                  string(s.Runtime),
		RuntimeAgentPrincipalID:  s.RuntimeAgentPrincipalID,
		RuntimeAgentCapabilities: capabilities,
		RuntimeAgentLastFailure:  failure,
		LastReportedAt:           s.LastReportedAt,
		CreatedAt:                s.CreatedAt,
		UpdatedAt:                s.UpdatedAt,
		DeletedAt:                s.DeletedAt,
	}, nil
}

func (m *clusterMapper) ToDomain(e *clusterEntity) (*delivery.Cluster, error) {
	var capabilities map[string]any
	if len(e.RuntimeAgentCapabilities) > 0 {
		if err := json.Unmarshal(e.RuntimeAgentCapabilities, &capabilities); err != nil {
			return nil, fmt.Errorf("decode runtime agent capabilities of cluster %s: %w", e.ID, err)
		}
	}
	var failure *delivery.RuntimeAgentFailure
	if len(e.RuntimeAgentLastFailure) > 0 {
		failure = &delivery.RuntimeAgentFailure{}
		if err := json.Unmarshal(e.RuntimeAgentLastFailure, failure); err != nil {
			return nil, fmt.Errorf("decode runtime agent failure of cluster %s: %w", e.ID, err)
		}
	}
	return delivery.NewCluster(delivery.NewClusterProps{
		OrganizationID:           e.OrganizationID,
		Slug:                     e.Slug,
		DisplayName:              e.DisplayName,
		Runtime:                  delivery.Runtime(e.Runtime),
		RuntimeAgentPrincipalID:  e.RuntimeAgentPrincipalID,
		RuntimeAgentCapabilities: capabilities,
		RuntimeAgentLastFailure:  failure,
		LastReportedAt:           utcPtr(e.LastReportedAt),
		CreatedAt:                utc(e.CreatedAt),
		UpdatedAt:                utc(e.UpdatedAt),
		DeletedAt:                utcPtr(e.DeletedAt),
	}, &e.ID)
}
