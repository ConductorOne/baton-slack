package slackapi

import (
	"context"
	"fmt"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The calls in this file are Enterprise Grid admin methods. They all use the
// user token, which must belong to an org admin or owner.

type InviteUserParams struct {
	TeamID     string
	ChannelIDs string
	Email      string
}

func workspaceRolePath(roleID string) (string, error) {
	switch roleID {
	case OwnerRoleID:
		return UrlPathSetOwner, nil
	case AdminRoleID:
		return UrlPathSetAdmin, nil
	case RegularRoleID, MemberRoleID:
		return UrlPathSetRegular, nil
	default:
		return "", status.Errorf(codes.InvalidArgument, "invalid role type: %s", roleID)
	}
}

// SetWorkspaceRole calls admin.users.setOwner, setAdmin or setRegular for
// roleID "owner", "admin", or "member" / "". Any other role is an error and
// sends nothing.
func (c *Client) SetWorkspaceRole(ctx context.Context, teamID string, userID string, roleID string) (*v2.RateLimitDescription, error) {
	path, err := workspaceRolePath(roleID)
	if err != nil {
		return nil, err
	}

	var response BaseResponse
	return c.post(ctx, path, &response, map[string]any{teamIDKey: teamID, userIDKey: userID}, false)
}

// AddUser calls admin.users.assign: adds an org member to a workspace.
func (c *Client) AddUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	var response BaseResponse
	return c.post(ctx, UrlPathUserAdd, &response, map[string]any{teamIDKey: teamID, userIDKey: userID}, false)
}

// RemoveUser calls admin.users.remove: removes a user from a workspace.
func (c *Client) RemoveUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	var response BaseResponse
	return c.post(ctx, UrlPathUserRemove, &response, map[string]any{teamIDKey: teamID, userIDKey: userID}, false)
}

// InviteUserToWorkspace calls admin.users.invite. ChannelIDs is a comma-separated list.
func (c *Client) InviteUserToWorkspace(ctx context.Context, p *InviteUserParams) (*v2.RateLimitDescription, error) {
	var response BaseResponse
	values := map[string]any{
		teamIDKey:     p.TeamID,
		"channel_ids": p.ChannelIDs,
		"email":       p.Email,
	}
	return c.post(ctx, UrlPathUserInvite, &response, values, false)
}

// GetRoleAssignments calls admin.roles.listAssignments, optionally for one role.
func (c *Client) GetRoleAssignments(ctx context.Context, roleID string, cursor string) ([]RoleAssignment, string, *v2.RateLimitDescription, error) {
	var response struct {
		BaseResponse
		RoleAssignments []RoleAssignment `json:"role_assignments"`
		Pagination
	}

	values := map[string]any{}
	if roleID != "" {
		values["role_ids"] = roleID
	}
	ratelimitData, err := c.post(ctx, UrlPathGetRoleAssignments, &response, withCursor(values, cursor), false)
	if err != nil {
		return nil, "", ratelimitData, err
	}
	return response.RoleAssignments, response.ResponseMetadata.NextCursor, ratelimitData, nil
}

type roleAssignmentResponse struct {
	BaseResponse
	RejectedUsers    []roleRejection `json:"rejected_users"`
	RejectedEntities []roleRejection `json:"rejected_entities"`
}

type roleRejection struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// withRejections adds Slack's rejection reasons to err, when there are any. User
// IDs are left out to keep user data out of errors.
func (r *roleAssignmentResponse) withRejections(err error) error {
	if len(r.RejectedUsers) == 0 && len(r.RejectedEntities) == 0 {
		return err
	}
	users := make([]string, 0, len(r.RejectedUsers))
	for _, u := range r.RejectedUsers {
		users = append(users, u.Error)
	}
	entities := make([]string, 0, len(r.RejectedEntities))
	for _, e := range r.RejectedEntities {
		entities = append(entities, e.ID+": "+e.Error)
	}
	return fmt.Errorf("%w - rejected users: %v, rejected entities: %v", err, users, entities)
}

func roleAssignmentParams(roleID, userID, teamID string) map[string]any {
	return map[string]any{
		"role_id":    roleID,
		"user_ids":   []string{userID},
		"entity_ids": []string{teamID},
	}
}

// AssignEnterpriseRole calls admin.roles.addAssignments as JSON for one user on one entity.
func (c *Client) AssignEnterpriseRole(ctx context.Context, roleID string, userID string, teamID string) (*v2.RateLimitDescription, error) {
	if c.enterpriseID == "" {
		return nil, status.Error(codes.FailedPrecondition, "enterprise ID is required for role assignment")
	}

	var response roleAssignmentResponse
	ratelimitData, err := c.postJSON(ctx, UrlPathAssignEnterpriseRole, &response, roleAssignmentParams(roleID, userID, teamID), false)
	if err != nil {
		return ratelimitData, response.withRejections(err)
	}
	return ratelimitData, nil
}

// UnassignEnterpriseRole calls admin.roles.removeAssignments as a form post for one user on one entity.
func (c *Client) UnassignEnterpriseRole(ctx context.Context, roleID string, userID string, teamID string) (*v2.RateLimitDescription, error) {
	if c.enterpriseID == "" {
		return nil, status.Error(codes.FailedPrecondition, "enterprise ID is required for role removal")
	}

	var response roleAssignmentResponse
	ratelimitData, err := c.post(ctx, UrlPathUnassignEnterpriseRole, &response, roleAssignmentParams(roleID, userID, teamID), false)
	if err != nil {
		return ratelimitData, response.withRejections(err)
	}
	return ratelimitData, nil
}
