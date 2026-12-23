package client

import (
	"strings"
	"testing"
	"time"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	"github.com/slack-go/slack"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestIsRateLimited(t *testing.T) {
	t.Run("nil annotations", func(t *testing.T) {
		if IsRateLimited(nil) {
			t.Error("expected false for nil annotations")
		}
	})

	t.Run("empty annotations", func(t *testing.T) {
		var annos annotations.Annotations
		if IsRateLimited(&annos) {
			t.Error("expected false for empty annotations")
		}
	})

	t.Run("overlimit annotation", func(t *testing.T) {
		var annos annotations.Annotations
		annos.WithRateLimiting(rateLimitDescription(4 * time.Second))
		if !IsRateLimited(&annos) {
			t.Error("expected true for overlimit annotation")
		}
	})

	t.Run("ok status annotation", func(t *testing.T) {
		var annos annotations.Annotations
		annos.WithRateLimiting(&v2.RateLimitDescription{
			Status:    v2.RateLimitDescription_STATUS_OK,
			Remaining: 50,
		})
		if IsRateLimited(&annos) {
			t.Error("expected false for OK status annotation")
		}
	})
}

func TestWrapErrorSetsRateLimitAnnotation(t *testing.T) {
	t.Run("rate limit error populates annotations", func(t *testing.T) {
		var annos annotations.Annotations
		err := &slack.RateLimitedError{RetryAfter: 4 * time.Second}
		wrappedErr := WrapError(err, "test", &annos)
		if wrappedErr == nil {
			t.Fatal("expected non-nil error")
		}
		if !IsRateLimited(&annos) {
			t.Error("expected rate limit annotation after WrapError with RateLimitedError")
		}
	})

	t.Run("rate limit error attaches details to gRPC status", func(t *testing.T) {
		err := &slack.RateLimitedError{RetryAfter: 4 * time.Second}
		wrappedErr := WrapError(err, "test", nil)
		st, ok := status.FromError(wrappedErr)
		if !ok {
			t.Fatal("expected gRPC status error")
		}
		found := false
		for _, detail := range st.Details() {
			if rl, ok := detail.(*v2.RateLimitDescription); ok {
				found = true
				if rl.Status != v2.RateLimitDescription_STATUS_OVERLIMIT {
					t.Errorf("expected STATUS_OVERLIMIT, got %v", rl.Status)
				}
				resetIn := time.Until(rl.ResetAt.AsTime())
				if resetIn < 1*time.Second || resetIn > 5*time.Second {
					t.Errorf("expected ResetAt ~4s from now, got %v", resetIn)
				}
			}
		}
		if !found {
			t.Error("expected RateLimitDescription in gRPC status details")
		}
	})

	t.Run("non-rate-limit error does not populate rate limit annotation", func(t *testing.T) {
		var annos annotations.Annotations
		err := slack.SlackErrorResponse{Err: "user_not_found"}
		wrappedErr := WrapError(err, "test", &annos)
		if wrappedErr == nil {
			t.Fatal("expected non-nil error")
		}
		if IsRateLimited(&annos) {
			t.Error("expected no rate limit annotation for user_not_found error")
		}
	})
}

func TestRateLimitOverride(t *testing.T) {
	rl := RateLimitOverride()
	if rl.Status != v2.RateLimitDescription_STATUS_OVERLIMIT {
		t.Errorf("expected STATUS_OVERLIMIT, got %v", rl.Status)
	}
	if rl.Remaining != 0 {
		t.Errorf("expected Remaining=0, got %d", rl.Remaining)
	}
	resetIn := time.Until(rl.ResetAt.AsTime())
	if resetIn < 55*time.Second || resetIn > 65*time.Second {
		t.Errorf("expected ResetAt ~60s from now, got %v", resetIn)
	}
}

func TestRateLimitOverrideReplacesExisting(t *testing.T) {
	// Simulate: WrapError sets a 4s annotation, then we override to 60s
	var annos annotations.Annotations
	annos.WithRateLimiting(rateLimitDescription(4 * time.Second))

	if !IsRateLimited(&annos) {
		t.Fatal("expected rate limited after initial annotation")
	}

	// Override
	annos.WithRateLimiting(RateLimitOverride())

	rl := &v2.RateLimitDescription{}
	ok, err := annos.Pick(rl)
	if err != nil || !ok {
		t.Fatal("expected to find rate limit annotation after override")
	}

	resetIn := time.Until(rl.ResetAt.AsTime())
	if resetIn < 55*time.Second {
		t.Errorf("expected override to set ResetAt ~60s from now, got %v", resetIn)
	}
}

func TestMapSlackErrorToGRPCCode(t *testing.T) {
	tests := []struct {
		slackError string
		want       codes.Code
	}{
		// Mappings that existed before the Slack Connect codes were added.
		{"invalid_auth", codes.Unauthenticated},
		{"token_revoked", codes.Unauthenticated},
		{"missing_scope", codes.PermissionDenied},
		{"no_permission", codes.PermissionDenied},
		{"not_allowed_token_type", codes.PermissionDenied},
		{"ratelimited", codes.Unavailable},
		{"user_not_found", codes.NotFound},
		{"no_such_subteam", codes.NotFound},
		{"user_already_team_member", codes.AlreadyExists},
		{"invalid_arguments", codes.InvalidArgument},
		{"two_factor_setup_required", codes.FailedPrecondition},
		{"internal_error", codes.Unavailable},
		{"fatal_error", codes.Internal},
		{"method_deprecated", codes.Unimplemented},
		{"something_new", codes.Unknown},

		// Slack Connect codes from conversations.inviteShared and conversations.join.
		{"channel_not_found", codes.NotFound},
		{"invalid_email", codes.InvalidArgument},
		{"recipients_not_specified", codes.InvalidArgument},
		{"invalid_channel_type", codes.InvalidArgument},
		{"already_in_channel", codes.AlreadyExists},
		{"restricted_action", codes.PermissionDenied},
		{"no_external_invite_permission", codes.PermissionDenied},
		{"not_owner", codes.PermissionDenied},
		{"not_in_channel", codes.FailedPrecondition},
		{"not_paid", codes.FailedPrecondition},
		{"not_allowed_for_grid_workspace", codes.FailedPrecondition},
		{"enterprise_is_restricted", codes.FailedPrecondition},
		{"cannot_share_mandatory_channel", codes.FailedPrecondition},
		{"connection_limit_exceeded", codes.FailedPrecondition},
		{"connection_limit_exceeded_pending", codes.FailedPrecondition},
		{"legacy_connection_limit_exceeded", codes.FailedPrecondition},
		{"member_limit_exceeded", codes.FailedPrecondition},
		{"inviter_email_not_verified", codes.FailedPrecondition},
		{"ratelimit", codes.Unavailable},
		{"too_many_emails", codes.InvalidArgument},
		{"channel_is_limited_access", codes.PermissionDenied},
		{"channel_archived", codes.FailedPrecondition},
		{"is_archived", codes.FailedPrecondition},
		{"cannot_share_cross_workspace_channel", codes.FailedPrecondition},
		{"method_not_supported_for_channel_type", codes.FailedPrecondition},
		{"app_cannot_join_channel", codes.FailedPrecondition},
		{"too_many_members", codes.FailedPrecondition},
		{"not_workspace_member", codes.FailedPrecondition},
		{"not_supported", codes.FailedPrecondition},
		{"team_added_to_org", codes.FailedPrecondition},
		{"org_login_required", codes.FailedPrecondition},
		{"accesslimited", codes.PermissionDenied},
		{"url_in_message", codes.InvalidArgument},
		{"message_too_long", codes.InvalidArgument},
		{"invite_lookup_error", codes.Internal},

		// Codes from approving, declining and listing invites, and from conversations.kick.
		{"invite_not_found", codes.NotFound},
		{"approval_not_found", codes.NotFound},
		{"missing_target_team", codes.InvalidArgument},
		{"invalid_link", codes.InvalidArgument},
		{"already_approved", codes.AlreadyExists},
		{"approval_inactive", codes.FailedPrecondition},
		{"inactive_invite", codes.FailedPrecondition},
		{"invalid_action", codes.FailedPrecondition},
		{"channel_conversion_in_progress", codes.FailedPrecondition},
		{"cant_kick_self", codes.FailedPrecondition},
		{"cant_kick_from_general", codes.FailedPrecondition},
		{"leave_failed", codes.FailedPrecondition},
	}

	for _, tc := range tests {
		t.Run(tc.slackError, func(t *testing.T) {
			if got := MapSlackErrorToGRPCCode(tc.slackError); got != tc.want {
				t.Errorf("MapSlackErrorToGRPCCode(%q) = %v, want %v", tc.slackError, got, tc.want)
			}
		})
	}
}

// MapSlackErrorToGRPCCode matches by substring and the first branch wins. A
// collision that maps to the same code passes the table test, so check the strings directly.
func TestSlackConnectCodesDoNotHitEarlierBranches(t *testing.T) {
	earlierPatterns := []string{
		"invalid_auth", "token_revoked", "token_expired", "not_authed", "account_inactive",
		"missing_scope", "access_denied", "not_allowed_token_type", "team_access_not_granted",
		"no_permission", "ekm_access_denied",
		"ratelimit",
		"user_not_found", "user_already_deleted",
		SlackErrNoSuchSubteam,
		"user_already_team_member",
		"invalid_arguments", "missing_argument", "invalid_arg_name", "invalid_array_arg",
		"invalid_charset", "invalid_form_data", "invalid_post_type", "missing_post_type", "limit_required",
		"two_factor_setup_required",
		"internal_error", "service_unavailable", "request_timeout",
		"fatal_error",
		"method_deprecated", "deprecated_endpoint",
	}
	slackConnectCodes := []string{
		"channel_not_found",
		"invalid_email", "recipients_not_specified", "invalid_channel_type",
		"already_in_channel",
		"restricted_action", "no_external_invite_permission", "not_owner",
		"not_in_channel", "not_paid", "not_allowed_for_grid_workspace", "enterprise_is_restricted",
		"cannot_share_mandatory_channel", "connection_limit_exceeded", "connection_limit_exceeded_pending",
		"legacy_connection_limit_exceeded", "member_limit_exceeded", "inviter_email_not_verified",
		"too_many_emails", "channel_is_limited_access", "channel_archived", "is_archived",
		"cannot_share_cross_workspace_channel", "method_not_supported_for_channel_type",
		"app_cannot_join_channel", "too_many_members", "not_workspace_member", "not_supported",
		"team_added_to_org", "org_login_required", "accesslimited", "url_in_message", "message_too_long",
		"invite_lookup_error", "invite_not_found", "approval_not_found", "missing_target_team", "invalid_link",
		"already_approved", "approval_inactive", "inactive_invite", "invalid_action",
		"channel_conversion_in_progress", "cant_kick_self", "cant_kick_from_general", "leave_failed",
	}
	for _, code := range slackConnectCodes {
		for _, pattern := range earlierPatterns {
			if strings.Contains(code, pattern) {
				t.Errorf("Slack Connect code %q contains earlier pattern %q", code, pattern)
			}
		}
	}
}
