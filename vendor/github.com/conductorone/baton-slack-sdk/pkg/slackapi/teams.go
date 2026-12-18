package slackapi

import (
	"context"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/slack-go/slack"
)

// GetTeams calls admin.teams.list for the Grid org with the user token.
func (c *Client) GetTeams(ctx context.Context, cursor string) ([]slack.Team, string, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		Teams []slack.Team `json:"teams"`
		Pagination
	}

	ratelimitData, err := c.post(ctx, UrlPathGetTeams, &response, withCursor(map[string]any{}, cursor), false)
	if err != nil {
		return nil, "", ratelimitData, err
	}
	return response.Teams, response.ResponseMetadata.NextCursor, ratelimitData, nil
}

// GetAuthTeamsList calls auth.teams.list with the bot token: the workspaces the
// org-wide app is approved for. With the user token, Slack was seen to list only
// the workspaces that user is also in, which would drop workspaces.
func (c *Client) GetAuthTeamsList(ctx context.Context, cursor string) ([]slack.Team, string, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		Teams []slack.Team `json:"teams"`
		Pagination
	}

	ratelimitData, err := c.post(ctx, UrlPathAuthTeamsList, &response, withCursor(map[string]any{}, cursor), true)
	if err != nil {
		return nil, "", ratelimitData, err
	}
	return response.Teams, response.ResponseMetadata.NextCursor, ratelimitData, nil
}
