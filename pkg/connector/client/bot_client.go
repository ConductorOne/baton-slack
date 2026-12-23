package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	"github.com/slack-go/slack"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Slack Connect methods that slack-go does not have. All need the bot scope
// conversations.connect:manage.
const (
	// https://docs.slack.dev/reference/methods/conversations.approveSharedInvite
	methodApproveSharedInvite = "conversations.approveSharedInvite"
	// https://docs.slack.dev/reference/methods/conversations.declineSharedInvite
	methodDeclineSharedInvite = "conversations.declineSharedInvite"
	// https://docs.slack.dev/reference/methods/conversations.listConnectInvites
	methodListConnectInvites = "conversations.listConnectInvites"

	// listConnectInvitesPageSize is Slack's maximum. The method is rate limited
	// to about one call a minute, so ask for as much as possible per call.
	listConnectInvitesPageSize = 500
)

// BotClient calls Slack Web API methods with the bot token. Unlike Client, it
// exists on every plan and honors the base URL override.
type BotClient struct {
	client *Client
}

// NewBotClient returns a BotClient for apiURL, which includes the /api/ path
// as slack.APIURL does.
func NewBotClient(httpClient *http.Client, botToken string, apiURL string) (*BotClient, error) {
	parsed, err := url.Parse(apiURL)
	if err != nil {
		return nil, fmt.Errorf("parsing Slack API URL: %w", err)
	}
	return &BotClient{
		client: &Client{
			baseUrl:  parsed,
			botToken: botToken,
			wrapper:  uhttp.NewBaseHttpClient(httpClient),
		},
	}, nil
}

// call posts to a Slack method and decodes the answer into target, which embeds
// base. An ok:false answer comes back as slack.SlackErrorResponse, the type
// slack-go returns, so callers handle both clients the same way.
func (b *BotClient) call(
	ctx context.Context,
	method string,
	payload map[string]interface{},
	target interface{},
	base *BaseResponse,
) (*v2.RateLimitDescription, error) {
	ratelimitData, err := b.client.post(ctx, method, target, payload, true)
	if !base.Ok && base.Error != "" {
		return ratelimitData, slack.SlackErrorResponse{Err: base.Error}
	}
	if err != nil {
		return ratelimitData, err
	}
	if !base.Ok {
		return ratelimitData, status.Errorf(codes.Internal, "%s returned neither ok nor an error", method)
	}
	return ratelimitData, nil
}

// ApproveSharedInvite approves an accepted Slack Connect invite. targetTeam may be empty.
func (b *BotClient) ApproveSharedInvite(ctx context.Context, inviteID string, targetTeam string) (*v2.RateLimitDescription, error) {
	return b.decideSharedInvite(ctx, methodApproveSharedInvite, inviteID, targetTeam)
}

// DeclineSharedInvite declines a Slack Connect invite. targetTeam may be empty.
func (b *BotClient) DeclineSharedInvite(ctx context.Context, inviteID string, targetTeam string) (*v2.RateLimitDescription, error) {
	return b.decideSharedInvite(ctx, methodDeclineSharedInvite, inviteID, targetTeam)
}

func (b *BotClient) decideSharedInvite(ctx context.Context, method string, inviteID string, targetTeam string) (*v2.RateLimitDescription, error) {
	payload := map[string]interface{}{"invite_id": inviteID}
	if targetTeam != "" {
		payload["target_team"] = targetTeam
	}
	var response BaseResponse
	return b.call(ctx, method, payload, &response, &response)
}

// ListConnectInvites returns one page of pending Slack Connect channel invites
// and the cursor of the next page, empty on the last one.
func (b *BotClient) ListConnectInvites(ctx context.Context, cursor string) ([]ConnectInvite, string, *v2.RateLimitDescription, error) {
	payload := map[string]interface{}{"count": listConnectInvitesPageSize}
	if cursor != "" {
		payload["cursor"] = cursor
	}
	var response struct {
		BaseResponse
		Pagination
		Invites []ConnectInvite `json:"invites"`
	}
	ratelimitData, err := b.call(ctx, methodListConnectInvites, payload, &response, &response.BaseResponse)
	if err != nil {
		return nil, "", ratelimitData, err
	}
	for i := range response.Invites {
		response.Invites[i].normalize()
	}
	return response.Invites, response.ResponseMetadata.NextCursor, ratelimitData, nil
}
