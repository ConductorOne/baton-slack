package slackapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/conductorone/baton-sdk/pkg/annotations"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	"github.com/slack-go/slack"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Slack error strings callers match on.
const (
	SlackErrUserAlreadyTeamMember = "user_already_team_member"
	SlackErrUserAlreadyDeleted    = "user_already_deleted"
	// SlackErrNoSuchSubteam is Slack's "No usergroup found". It maps to NotFound,
	// though the connectors have also seen it, transiently, for live groups.
	SlackErrNoSuchSubteam = "no_such_subteam"
	// SlackErrOrgAdminToRegular is how admin.users.setRegular refuses an org-level admin or owner.
	SlackErrOrgAdminToRegular = "cannot_set_org_admin_to_regular_at_workspace_level"
)

type slackErrorRule struct {
	code    codes.Code
	matches []string
}

// slackErrorRules is checked in order; the first rule with a substring of the
// lower-cased Slack error wins.
var slackErrorRules = []slackErrorRule{
	{codes.Unauthenticated, []string{"invalid_auth", "token_revoked", "token_expired", "not_authed", "account_inactive"}},
	{codes.PermissionDenied, []string{
		"missing_scope", "access_denied", "not_allowed_token_type",
		"team_access_not_granted", "no_permission", "ekm_access_denied",
	}},
	// conversations.inviteShared returns "ratelimit" for its per-user limit on
	// invites by email; "ratelimited" contains it.
	{codes.Unavailable, []string{"ratelimit"}},
	{codes.NotFound, []string{"user_not_found", SlackErrUserAlreadyDeleted, SlackErrNoSuchSubteam}},
	{codes.AlreadyExists, []string{SlackErrUserAlreadyTeamMember}},
	{codes.InvalidArgument, []string{
		"invalid_arguments", "missing_argument", "invalid_arg_name",
		"invalid_array_arg", "invalid_charset", "invalid_form_data", "invalid_post_type",
		"missing_post_type", "limit_required",
	}},
	{codes.FailedPrecondition, []string{
		"two_factor_setup_required", "cannot_modify_primary_owner", "invalid_role_for_user",
		"user_must_be_in_workspace", SlackErrOrgAdminToRegular,
	}},
	{codes.Unavailable, []string{"internal_error", "service_unavailable", "request_timeout"}},
	{codes.Internal, []string{"fatal_error"}},
	{codes.Unimplemented, []string{"method_deprecated", "deprecated_endpoint"}},

	// Slack Connect codes, from conversations.inviteShared and conversations.join.
	{codes.NotFound, []string{"channel_not_found"}},
	{codes.InvalidArgument, []string{
		"invalid_email", "recipients_not_specified", "invalid_channel_type", "too_many_emails",
		"url_in_message", "message_too_long",
	}},
	{codes.AlreadyExists, []string{"already_in_channel"}},
	{codes.PermissionDenied, []string{
		"restricted_action", "no_external_invite_permission", "not_owner",
		"channel_is_limited_access", "accesslimited",
	}},
	{codes.Internal, []string{"invite_lookup_error", "invite_not_found"}},
	// connection_limit_exceeded also matches the legacy_ prefixed and _pending
	// suffixed variants.
	{codes.FailedPrecondition, []string{
		"not_in_channel", "not_paid", "not_allowed_for_grid_workspace",
		"enterprise_is_restricted", "cannot_share_mandatory_channel", "connection_limit_exceeded",
		"member_limit_exceeded", "inviter_email_not_verified", "channel_archived", "is_archived",
		"cannot_share_cross_workspace_channel", "method_not_supported_for_channel_type",
		"app_cannot_join_channel", "too_many_members", "not_workspace_member", "not_supported",
		"team_added_to_org", "org_login_required",
	}},
}

func MapSlackErrorToGRPCCode(slackError string) codes.Code {
	lowered := strings.ToLower(slackError)
	for _, rule := range slackErrorRules {
		if containsAny(lowered, rule.matches...) {
			return rule.code
		}
	}
	return codes.Unknown
}

func containsAny(s string, substrs ...string) bool {
	for _, substr := range substrs {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

// WrapError maps an error from the slack-go library to a gRPC status error.
// When annos is non-nil and the error is a rate limit, the rate-limit
// description is added to it so the caller can return it in SyncOpResults.
func WrapError(err error, contextMsg string, annos *annotations.Annotations) error {
	if err == nil {
		return nil
	}

	var rateLimitErr *slack.RateLimitedError
	if errors.As(err, &rateLimitErr) {
		rlDesc := rateLimitDescription(rateLimitErr.RetryAfter)
		if annos != nil {
			annos.WithRateLimiting(rlDesc)
		}
		return wrapErrorWithRateLimitDetails(codes.Unavailable, contextMsg, rlDesc, err)
	}

	var statusErr slack.StatusCodeError
	if errors.As(err, &statusErr) {
		grpcCode := httpStatusToGRPCCode(statusErr.Code)
		contextMsg = fmt.Sprintf("Slack-go API HTTP error: %s : %s", statusErr.Status, contextMsg)
		return uhttp.WrapErrors(grpcCode, contextMsg, err)
	}

	var slackErrResp slack.SlackErrorResponse
	if errors.As(err, &slackErrResp) {
		grpcCode := MapSlackErrorToGRPCCode(slackErrResp.Err)
		if len(slackErrResp.ResponseMetadata.Messages) > 0 {
			contextMsg = fmt.Sprintf("%s (details: %v)", contextMsg, slackErrResp.ResponseMetadata.Messages)
		}
		if len(slackErrResp.ResponseMetadata.Warnings) > 0 {
			contextMsg = fmt.Sprintf("%s (warnings: %v)", contextMsg, slackErrResp.ResponseMetadata.Warnings)
		}
		// Every error MapSlackErrorToGRPCCode calls Unavailable (ratelimited,
		// internal_error, service_unavailable, ...) gets a default backoff: slack-go
		// handles a real 429 above, so no Retry-After value reaches this branch.
		if grpcCode == codes.Unavailable {
			rlDesc := rateLimitDescription(defaultRateLimitRetryAfter)
			if annos != nil {
				annos.WithRateLimiting(rlDesc)
			}
			return wrapErrorWithRateLimitDetails(grpcCode, contextMsg, rlDesc, err)
		}
		return uhttp.WrapErrors(grpcCode, contextMsg, err)
	}

	if code := status.Code(err); code != codes.OK {
		return uhttp.WrapErrors(code, contextMsg, err)
	}
	return uhttp.WrapErrors(codes.Unknown, contextMsg, err)
}

func httpStatusToGRPCCode(httpStatus int) codes.Code {
	switch httpStatus {
	case http.StatusBadRequest:
		return codes.Internal
	case http.StatusUnauthorized:
		return codes.Unauthenticated
	case http.StatusForbidden:
		return codes.PermissionDenied
	case http.StatusNotFound:
		return codes.NotFound
	case http.StatusConflict:
		return codes.AlreadyExists
	case http.StatusTooManyRequests:
		return codes.Unavailable
	case http.StatusInternalServerError:
		return codes.Internal
	case http.StatusServiceUnavailable:
		return codes.Unavailable
	default:
		return codes.Unknown
	}
}

// ErrorWithGrpcCodeFromBytes reads a Slack response body and returns a gRPC
// status error when it says {"ok":false,"error":"..."}, nil otherwise.
func ErrorWithGrpcCodeFromBytes(bodyBytes []byte) error {
	var res SlackErrorResponse
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return fmt.Errorf("error parsing Slack API response: %w", err)
	}

	if res.Ok || res.Error == "" {
		return nil
	}

	return uhttp.WrapErrors(
		MapSlackErrorToGRPCCode(res.Error),
		fmt.Sprintf("Slack API error: %s", res.Error),
		fmt.Errorf("slack error: %s", res.Error),
	)
}
