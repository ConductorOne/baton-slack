package slackapi

import (
	"context"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
)

// SlackEnterpriseService is the seam connector tests replace with
// MockSlackEnterpriseService: the workspace membership and role calls.
type SlackEnterpriseService interface {
	AddUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	RemoveUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	GetWorkspaceUserRole(ctx context.Context, teamID, userID string) (*WorkspaceUserRole, *v2.RateLimitDescription, error)
	SetWorkspaceRole(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error)
	GetWorkspaceNames(ctx context.Context, ss sessions.SessionStore, workspaceIDs []string) (map[string]string, []string, error)
}

// SlackEnterpriseServiceImpl forwards every call to a Client.
type SlackEnterpriseServiceImpl struct {
	client *Client
}

var _ SlackEnterpriseService = (*SlackEnterpriseServiceImpl)(nil)

func NewSlackEnterpriseService(client *Client) SlackEnterpriseService {
	return &SlackEnterpriseServiceImpl{client: client}
}

func (s *SlackEnterpriseServiceImpl) AddUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	return s.client.AddUser(ctx, teamID, userID)
}

func (s *SlackEnterpriseServiceImpl) RemoveUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	return s.client.RemoveUser(ctx, teamID, userID)
}

func (s *SlackEnterpriseServiceImpl) GetWorkspaceUserRole(ctx context.Context, teamID, userID string) (*WorkspaceUserRole, *v2.RateLimitDescription, error) {
	return s.client.GetWorkspaceUserRole(ctx, teamID, userID)
}

func (s *SlackEnterpriseServiceImpl) SetWorkspaceRole(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error) {
	return s.client.SetWorkspaceRole(ctx, teamID, userID, roleID)
}

func (s *SlackEnterpriseServiceImpl) GetWorkspaceNames(ctx context.Context, ss sessions.SessionStore, workspaceIDs []string) (map[string]string, []string, error) {
	return s.client.GetWorkspaceNames(ctx, ss, workspaceIDs)
}
