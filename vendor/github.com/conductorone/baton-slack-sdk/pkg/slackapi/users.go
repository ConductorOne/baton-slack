package slackapi

import (
	"context"
	"fmt"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
)

// withCursor adds cursor to values unless it is empty: Slack rejects an empty cursor argument.
func withCursor(values map[string]any, cursor string) map[string]any {
	if cursor != "" {
		values[cursorKey] = cursor
	}
	return values
}

// GetUserInfo calls users.info with the bot token.
func (c *Client) GetUserInfo(ctx context.Context, userID string) (*User, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		User *User `json:"user"`
	}

	ratelimitData, err := c.post(ctx, UrlPathGetUserInfo, &response, map[string]any{"user": userID}, true)
	if err != nil {
		return nil, ratelimitData, err
	}
	return response.User, ratelimitData, nil
}

// GetUsers calls users.list for one workspace with the bot token and returns the next cursor.
func (c *Client) GetUsers(ctx context.Context, teamID string, cursor string) ([]User, string, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		Users []User `json:"members"`
		Pagination
	}

	values := withCursor(map[string]any{teamIDKey: teamID}, cursor)
	ratelimitData, err := c.post(ctx, UrlPathGetUsers, &response, values, true)
	if err != nil {
		return nil, "", ratelimitData, err
	}
	return response.Users, response.ResponseMetadata.NextCursor, ratelimitData, nil
}

// GetUsersAdmin calls admin.users.list across the Grid org with the user token.
func (c *Client) GetUsersAdmin(ctx context.Context, cursor string) ([]UserAdmin, string, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		Users []UserAdmin `json:"users"`
		Pagination
	}

	ratelimitData, err := c.post(ctx, UrlPathGetUsersAdmin, &response, withCursor(map[string]any{}, cursor), false)
	if err != nil {
		return nil, "", ratelimitData, err
	}
	return response.Users, response.ResponseMetadata.NextCursor, ratelimitData, nil
}

// GetWorkspaceUserRole pages through the admins and owners of teamID and
// returns userID's flags. A user who is neither comes back with Found false.
// Slack has no workspace-scoped single-user lookup: users.info takes no team_id.
func (c *Client) GetWorkspaceUserRole(ctx context.Context, teamID string, userID string) (*WorkspaceUserRole, *v2.RateLimitDescription, error) {
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		var response struct {
			BaseResponse
			Users []UserAdmin `json:"users"`
			Pagination
		}

		// include_admins and include_owners together return the union of both.
		values := withCursor(map[string]any{
			teamIDKey:        teamID,
			"include_admins": true,
			"include_owners": true,
		}, cursor)
		ratelimitData, err := c.post(ctx, UrlPathGetUsersAdmin, &response, values, false)
		if err != nil {
			return nil, ratelimitData, err
		}

		for _, user := range response.Users {
			if user.ID == userID {
				return &WorkspaceUserRole{
					Found:          true,
					IsPrimaryOwner: user.IsPrimaryOwner,
					IsOwner:        user.IsOwner,
					IsAdmin:        user.IsAdmin,
				}, ratelimitData, nil
			}
		}

		nextCursor := response.ResponseMetadata.NextCursor
		if nextCursor == "" {
			return &WorkspaceUserRole{}, ratelimitData, nil
		}
		if nextCursor == cursor {
			return nil, ratelimitData, fmt.Errorf("admin.users.list returned the same cursor twice for team %s", teamID)
		}
		cursor = nextCursor
	}
}
