package slackapi

import (
	"context"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
)

// MockSlackEnterpriseService is a SlackEnterpriseService for connector tests.
// Set the Func field for each call the test makes; calling one left nil panics,
// which flags a call the test did not expect.
type MockSlackEnterpriseService struct {
	AddUserFunc              func(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	RemoveUserFunc           func(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	GetWorkspaceUserRoleFunc func(ctx context.Context, teamID, userID string) (*WorkspaceUserRole, *v2.RateLimitDescription, error)
	SetWorkspaceRoleFunc     func(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error)
	GetWorkspaceNamesFunc    func(ctx context.Context, ss sessions.SessionStore, workspaceIDs []string) (map[string]string, []string, error)
}

var _ SlackEnterpriseService = (*MockSlackEnterpriseService)(nil)

func (m *MockSlackEnterpriseService) AddUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	return m.AddUserFunc(ctx, teamID, userID)
}

func (m *MockSlackEnterpriseService) RemoveUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	return m.RemoveUserFunc(ctx, teamID, userID)
}

func (m *MockSlackEnterpriseService) GetWorkspaceUserRole(ctx context.Context, teamID, userID string) (*WorkspaceUserRole, *v2.RateLimitDescription, error) {
	return m.GetWorkspaceUserRoleFunc(ctx, teamID, userID)
}

func (m *MockSlackEnterpriseService) SetWorkspaceRole(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error) {
	return m.SetWorkspaceRoleFunc(ctx, teamID, userID, roleID)
}

func (m *MockSlackEnterpriseService) GetWorkspaceNames(
	ctx context.Context,
	ss sessions.SessionStore,
	workspaceIDs []string,
) (map[string]string, []string, error) {
	return m.GetWorkspaceNamesFunc(ctx, ss, workspaceIDs)
}
