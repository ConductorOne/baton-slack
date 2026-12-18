package slackapi

import (
	"context"
	"strings"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/slack-go/slack"
)

// GetUserGroups calls usergroups.list for one workspace with the bot token.
func (c *Client) GetUserGroups(ctx context.Context, teamID string) ([]slack.UserGroup, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		UserGroups []slack.UserGroup `json:"usergroups"`
	}

	ratelimitData, err := c.post(ctx, UrlPathGetUserGroups, &response, map[string]any{teamIDKey: teamID}, true)
	if err != nil {
		return nil, ratelimitData, err
	}
	return response.UserGroups, ratelimitData, nil
}

// GetUserGroupMembers calls usergroups.users.list with the bot token. Slack
// requires team_id for an org-level token and ignores it for a workspace token.
func (c *Client) GetUserGroupMembers(ctx context.Context, userGroupID string, teamID string) ([]string, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		Users []string `json:"users"`
	}

	values := map[string]any{
		teamIDKey:   teamID,
		"usergroup": userGroupID,
	}
	ratelimitData, err := c.post(ctx, UrlPathGetUserGroupMembers, &response, values, true)
	if err != nil {
		return nil, ratelimitData, err
	}
	return response.Users, ratelimitData, nil
}

// UpdateUserGroupMembers calls usergroups.users.update with the user token.
// It replaces the whole member list with users.
func (c *Client) UpdateUserGroupMembers(ctx context.Context, userGroupID string, teamID string, users []string) (*v2.RateLimitDescription, error) {
	var response BaseResponse

	values := map[string]any{
		"usergroup": userGroupID,
		teamIDKey:   teamID,
		"users":     strings.Join(users, ","),
	}
	return c.post(ctx, UrlPathUpdateUserGroupMembers, &response, values, false)
}
