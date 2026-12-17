package apiserver

import (
	"errors"
	"net/http"
	"sort"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

var errPlaybackPermission = errors.New(
	"playback permission denied",
)

type playbackToolRequirement struct {
	Tool      string
	Sensitive bool
}

// playbackToolRequirements collects every tool involved
// in resolving the playback resource.
//
// Dependencies are checked conservatively, even when
// a conditional source might not execute.
func playbackToolRequirements(
	definition plugins.WidgetDefinition,
	resource plugins.WidgetResource,
) ([]playbackToolRequirement, error) {
	sources := make(map[string]plugins.WidgetSource)

	for _, source := range definition.Sources {
		if _, exists := sources[source.ID]; exists {
			return nil, errPlaybackPermission
		}

		sources[source.ID] = source
	}

	visiting := make(map[string]bool)
	visited := make(map[string]bool)
	required := make(map[playbackToolRequirement]bool)

	var visit func(string, int) error

	visit = func(id string, depth int) error {
		if depth >= 8 || visiting[id] {
			return errPlaybackPermission
		}

		if visited[id] {
			return nil
		}

		if len(visited)+len(visiting) >= 8 {
			return errPlaybackPermission
		}

		source, ok := sources[id]

		if !ok || source.Tool == "" {
			return errPlaybackPermission
		}

		visiting[id] = true
		defer delete(visiting, id)

		dependencies := make(map[string]struct{})

		collectActionSources(
			source.Arguments,
			dependencies,
		)

		collectActionSources(
			source.When,
			dependencies,
		)

		if len(dependencies) > 2 {
			return errPlaybackPermission
		}

		for dependency := range dependencies {
			if err := visit(
				dependency,
				depth+1,
			); err != nil {
				return err
			}
		}

		required[playbackToolRequirement{
			Tool: source.Tool,
		}] = true

		visited[id] = true

		return nil
	}

	if err := visit(resource.Source, 0); err != nil {
		return nil, err
	}

	if resource.Resolver != nil {
		if resource.Resolver.Tool == "" {
			return nil, errPlaybackPermission
		}

		required[playbackToolRequirement{
			Tool:      resource.Resolver.Tool,
			Sensitive: true,
		}] = true
	}

	result := make(
		[]playbackToolRequirement,
		0,
		len(required),
	)

	for requirement := range required {
		result = append(result, requirement)
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Tool == result[j].Tool {
			return !result[i].Sensitive &&
				result[j].Sensitive
		}

		return result[i].Tool < result[j].Tool
	})

	return result, nil
}

func (s *widgetRuntime) authorizePlaybackTools(
	r *http.Request,
	definition plugins.WidgetDefinition,
	resource plugins.WidgetResource,
) error {
	requirements, err := playbackToolRequirements(
		definition,
		resource,
	)
	if err != nil {
		return errPlaybackPermission
	}

	vars := mux.Vars(r)

	for _, requirement := range requirements {
		ctx := r.Context()

		if requirement.Sensitive {
			ctx = mcp.WithSensitiveCall(ctx)
		}

		if err := s.mcp.AuthorizeReadOnlyTool(
			r.Clone(ctx),
			vars["connectorId"],
			vars["pluginId"],
			requirement.Tool,
			"",
		); err != nil {
			return errPlaybackPermission
		}
	}

	return nil
}
