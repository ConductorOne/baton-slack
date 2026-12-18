package slackapi

import (
	"context"

	"github.com/conductorone/baton-sdk/pkg/session"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
	"github.com/slack-go/slack"
)

var workspaceNameNamespace = sessions.WithPrefix("workspace_name")

// SetWorkspaceNames caches workspace ID to name in the session store, so later
// sync steps can name a workspace without another API call.
func SetWorkspaceNames(ctx context.Context, ss sessions.SessionStore, workspaces []slack.Team) error {
	workspaceMap := make(map[string]string, len(workspaces))
	for _, workspace := range workspaces {
		workspaceMap[workspace.ID] = workspace.Name
	}
	return session.SetManyJSON(ctx, ss, workspaceMap, workspaceNameNamespace)
}

// GetWorkspaceNames reads cached names for workspaceIDs and returns the ones
// it found plus the IDs that had no entry. Empty IDs are skipped.
func GetWorkspaceNames(ctx context.Context, ss sessions.SessionStore, workspaceIDs []string) (map[string]string, []string, error) {
	validIDs := make([]string, 0, len(workspaceIDs))
	for _, id := range workspaceIDs {
		if id != "" {
			validIDs = append(validIDs, id)
		}
	}

	if len(validIDs) == 0 {
		return make(map[string]string), []string{}, nil
	}

	found, err := session.GetManyJSON[string](ctx, ss, validIDs, workspaceNameNamespace)
	if err != nil {
		return nil, nil, err
	}

	missing := make([]string, 0)
	for _, id := range validIDs {
		if _, exists := found[id]; !exists {
			missing = append(missing, id)
		}
	}
	return found, missing, nil
}

func (c *Client) SetWorkspaceNames(ctx context.Context, ss sessions.SessionStore, workspaces []slack.Team) error {
	return SetWorkspaceNames(ctx, ss, workspaces)
}

func (c *Client) GetWorkspaceNames(ctx context.Context, ss sessions.SessionStore, workspaceIDs []string) (map[string]string, []string, error) {
	return GetWorkspaceNames(ctx, ss, workspaceIDs)
}
