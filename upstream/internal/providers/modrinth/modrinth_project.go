package modrinth

import (
	"context"
	"fmt"

	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/retry"
)

func (p *Provider) getProject(
	ctx context.Context,
	id string,
) (project *projectResponse, err error) {
	project = &projectResponse{}
	if err := p.requestJSON(
		ctx,
		projectUrl(id),
		project,
		upstream.ErrProjectNotFound,
	); err != nil {
		return nil, err
	}
	if project.ID == "" {
		return nil, fmt.Errorf("modrinth: project %q has no ID", id)
	}
	return project, nil
}

// getProjectsByIds resolves project IDs in deterministic bounded batches. A
// failed batch records its error against every ID it carried; an omitted ID has
// neither an entry nor an error. A throttle ends the fan-out.
func (p *Provider) getProjectsByIds(
	ctx context.Context,
	ids []string,
) (map[string]*projectResponse, map[string]error) {
	projects, errs, _ := retry.Batch[string, *projectResponse]{
		Size: batchSize,
		Resolve: func(
			ctx context.Context,
			batch []string,
		) (map[string]*projectResponse, map[string]error, error) {
			var list []*projectResponse
			if err := p.requestJSON(ctx, projectsByIdsUrl(batch), &list, nil); err != nil {
				return nil, nil, err
			}
			found := make(map[string]*projectResponse, len(list))
			for _, project := range list {
				if project != nil {
					found[project.ID] = project
				}
			}
			return found, nil, nil
		},
	}.All(ctx, ids)
	return projects, errs
}
