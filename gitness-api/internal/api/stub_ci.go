package api

import (
	"context"

	"gitness-api/internal/core"
)

func (s *API) lastPipeline(ctx context.Context, p *core.Project, sha string) (M, error) {
	return nil, nil
}
func (s *API) headPipeline(ctx context.Context, m *mergeRequest) (M, error) { return nil, nil }
