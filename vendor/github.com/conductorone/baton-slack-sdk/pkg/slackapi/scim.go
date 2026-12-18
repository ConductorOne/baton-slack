package slackapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	scimPatchOpSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimMembersPath   = "members"
)

func (c *Client) scimListURL(template string, query map[string]any) *url.URL {
	return c.getUrl(fmt.Sprintf(template, c.scimVersion), query, true)
}

// scimResourceURL builds the URL of one SCIM user or group. url.JoinPath
// resolves "." and ".." and splits on "/", so an ID holding them would point
// the request, including a DELETE, at another resource. Slack IDs never do.
func (c *Client) scimResourceURL(template string, id string) (*url.URL, error) {
	if id == "" || id == "." || id == ".." || strings.Contains(id, "/") {
		return nil, status.Errorf(codes.InvalidArgument, "invalid SCIM resource ID %q", id)
	}
	return c.getUrl(fmt.Sprintf(template, c.scimVersion, id), nil, true), nil
}

// ListIDPGroups reads one page of SCIM groups. startIndex is 1-based.
func (c *Client) ListIDPGroups(ctx context.Context, startIndex int, count int) (*SCIMResponse[GroupResource], *v2.RateLimitDescription, error) {
	var response SCIMResponse[GroupResource]
	query := map[string]any{"startIndex": startIndex, "count": count}
	ratelimitData, err := c.doRequest(
		ctx,
		http.MethodGet,
		c.scimListURL(UrlPathIDPGroups, query),
		&response,
		WithBearerToken(c.token),
	)
	if err != nil {
		return nil, ratelimitData, fmt.Errorf("error fetching IDP groups: %w", err)
	}
	return &response, ratelimitData, nil
}

// ListIDPUsers reads one page of SCIM users. startIndex is 1-based.
func (c *Client) ListIDPUsers(ctx context.Context, startIndex int, count int) (*SCIMResponse[UserResource], *v2.RateLimitDescription, error) {
	var response SCIMResponse[UserResource]
	query := map[string]any{"startIndex": startIndex, "count": count}
	ratelimitData, err := c.doRequest(
		ctx,
		http.MethodGet,
		c.scimListURL(UrlPathIDPUsers, query),
		&response,
		WithBearerToken(c.token),
	)
	if err != nil {
		return nil, ratelimitData, fmt.Errorf("error fetching IDP users: %w", err)
	}
	return &response, ratelimitData, nil
}

func (c *Client) GetIDPGroup(ctx context.Context, groupID string) (*GroupResource, *v2.RateLimitDescription, error) {
	return c.getIDPGroup(ctx, groupID)
}

func (c *Client) getIDPGroup(ctx context.Context, groupID string, options ...uhttp.RequestOption) (*GroupResource, *v2.RateLimitDescription, error) {
	groupURL, err := c.scimResourceURL(UrlPathIDPGroup, groupID)
	if err != nil {
		return nil, nil, err
	}

	var response GroupResource
	options = append(options, WithBearerToken(c.token))
	ratelimitData, err := c.doRequest(ctx, http.MethodGet, groupURL, &response, options...)
	if err != nil {
		return nil, ratelimitData, fmt.Errorf("error fetching IDP group: %w", err)
	}
	return &response, ratelimitData, nil
}

// isGroupMember reads the group past uhttp's GET cache: a grant or revoke
// decided on a cached member list can skip a change that is still needed.
func (c *Client) isGroupMember(ctx context.Context, groupID string, user string) (bool, *v2.RateLimitDescription, error) {
	group, ratelimitData, err := c.getIDPGroup(ctx, groupID, uhttp.WithNoCache())
	if err != nil {
		return false, ratelimitData, err
	}
	for _, member := range group.Members {
		if member.Value == user {
			return true, ratelimitData, nil
		}
	}
	return false, ratelimitData, nil
}

// AddUserToGroup adds user to a SCIM group. A user already in the group is a
// success with no PATCH. The PATCH names only the new member: "add" on a
// multi-valued attribute adds values (RFC 7644 3.5.2.1).
func (c *Client) AddUserToGroup(ctx context.Context, groupID string, user string) (*v2.RateLimitDescription, error) {
	isMember, ratelimitData, err := c.isGroupMember(ctx, groupID, user)
	if err != nil {
		return ratelimitData, err
	}
	if isMember {
		return ratelimitData, nil
	}

	ratelimitData, err = c.patchGroupMembers(ctx, groupID, "add", user)
	if err != nil {
		return ratelimitData, fmt.Errorf("error adding user to IDP group: %w", err)
	}
	return ratelimitData, nil
}

// RemoveUserFromGroup removes user from a SCIM group and reports whether the
// user was a member. Slack documents {"op":"remove","path":"members","value":[...]}
// for removing one member; unlike "replace" with the remaining list, it also
// works for the last member and can't drop a member added concurrently.
func (c *Client) RemoveUserFromGroup(ctx context.Context, groupID string, user string) (bool, *v2.RateLimitDescription, error) {
	isMember, ratelimitData, err := c.isGroupMember(ctx, groupID, user)
	if err != nil {
		return false, ratelimitData, err
	}
	if !isMember {
		return false, ratelimitData, nil
	}

	ratelimitData, err = c.patchGroupMembers(ctx, groupID, "remove", user)
	if err != nil {
		return false, ratelimitData, fmt.Errorf("error removing user from IDP group: %w", err)
	}
	return true, ratelimitData, nil
}

func (c *Client) patchGroupMembers(ctx context.Context, groupID string, op string, user string) (*v2.RateLimitDescription, error) {
	requestBody := PatchOp{
		Schemas: []string{scimPatchOpSchema},
		Operations: []ScimOperate{{
			Op:    op,
			Path:  scimMembersPath,
			Value: []UserID{{Value: user}},
		}},
	}

	groupURL, err := c.scimResourceURL(UrlPathIDPGroup, groupID)
	if err != nil {
		return nil, err
	}

	var response *GroupResource
	ratelimitData, err := c.doRequest(
		ctx,
		http.MethodPatch,
		groupURL,
		&response,
		WithBearerToken(c.token),
		uhttp.WithJSONBody(requestBody),
	)
	if err != nil {
		return ratelimitData, fmt.Errorf("error patching IDP group: %w", err)
	}
	return ratelimitData, nil
}

// DisableUser deactivates a user with SCIM DELETE /Users/<id>, which Slack
// documents as "Sets a Slack user to deactivated", not a hard delete.
func (c *Client) DisableUser(ctx context.Context, userID string) (*v2.RateLimitDescription, error) {
	userURL, err := c.scimResourceURL(UrlPathIDPUser, userID)
	if err != nil {
		return nil, err
	}

	var response any
	ratelimitData, err := c.doRequest(ctx, http.MethodDelete, userURL, &response, WithBearerToken(c.token))
	if err != nil {
		return ratelimitData, fmt.Errorf("error disabling user: %w", err)
	}
	return ratelimitData, nil
}

// EnableUser reactivates a user by patching active to true.
func (c *Client) EnableUser(ctx context.Context, userID string) (*v2.RateLimitDescription, error) {
	requestBody := map[string]any{
		"schemas": []string{scimPatchOpSchema},
		"Operations": []map[string]any{{
			"path":  "active",
			"op":    "replace",
			"value": true,
		}},
	}

	userURL, err := c.scimResourceURL(UrlPathIDPUser, userID)
	if err != nil {
		return nil, err
	}

	var response any
	ratelimitData, err := c.doRequest(
		ctx,
		http.MethodPatch,
		userURL,
		&response,
		WithBearerToken(c.token),
		uhttp.WithJSONBody(requestBody),
	)
	if err != nil {
		return ratelimitData, fmt.Errorf("error enabling user: %w", err)
	}
	return ratelimitData, nil
}
