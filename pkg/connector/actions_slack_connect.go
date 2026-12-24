package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	config_sdk "github.com/conductorone/baton-sdk/pb/c1/config/v1"
	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/actions"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	"github.com/conductorone/baton-sdk/pkg/connectorbuilder"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	"github.com/conductorone/baton-slack/pkg/connector/client"
	"github.com/grpc-ecosystem/go-grpc-middleware/logging/zap/ctxzap"
	"github.com/slack-go/slack"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

// The Slack Connect actions are registered on the workspace resource type, not
// as global actions.
const (
	ActionInviteExternalUserToChannel = "invite_external_user_to_channel"
	ActionApproveSlackConnectInvite   = "approve_slack_connect_invite"
	ActionDeclineSlackConnectInvite   = "decline_slack_connect_invite"
	ActionListSlackConnectInvites     = "list_slack_connect_invites"
	ActionRemoveUserFromChannel       = "remove_user_from_channel"
)

const (
	channelIDKey             = "channel_id"
	emailKey                 = "email"
	externalLimitedKey       = "external_limited"
	inviteIDKey              = "invite_id"
	isLegacySharedChannelKey = "is_legacy_shared_channel"
	targetTeamKey            = "target_team"
	inviteIDsKey             = "invite_ids"
	countKey                 = "count"
	invitesJSONKey           = "invites_json"

	slackErrNotInChannel     = "not_in_channel"
	slackErrAlreadyInChannel = "already_in_channel"
	slackErrAlreadyApproved  = "already_approved"
	slackErrApprovalInactive = "approval_inactive"
	slackErrInactiveInvite   = "inactive_invite"
	slackErrMissingScope     = "missing_scope"
	slackErrRestrictedAction = "restricted_action"
	slackErrChannelNotFound  = "channel_not_found"
	slackErrRateLimited      = "ratelimited"
)

// Limits on waiting for Slack's rate limit between pages. The retries are for one
// page and the wait is for one whole action. C1 gives a hosted action about four
// minutes, so a longer one should fail with the rate limit, not run out of time.
const (
	defaultRateLimitWait = time.Minute
	maxRateLimitWait     = 3 * time.Minute
	maxRateLimitRetries  = 3 // per page
)

var _ connectorbuilder.ResourceActionProvider = (*workspaceResourceType)(nil)

var inviteExternalUserToChannelSchema = &v2.BatonActionSchema{
	Name:        ActionInviteExternalUserToChannel,
	DisplayName: "Invite External User to Channel (Slack Connect)",
	Description: "Send a Slack Connect invitation that invites one person outside your Slack organization to a channel. " +
		"The person keeps their own Slack account and must accept the invitation in Slack before they can see the channel; " +
		"this action does not wait for them to accept. " +
		"Requirements: a paid Slack plan; the bot token has the conversations.connect:write scope; " +
		"the workspace allows apps to send Slack Connect invitations; " +
		"and the Slack app is a member of the channel (it joins a public channel by itself, " +
		"but a channel member must add it to a private channel).",
	Arguments: []*config_sdk.Field{
		{
			Name:        channelIDKey,
			DisplayName: "Channel ID",
			Description: "ID of the Slack channel to invite the person to, for example C0123456789. " +
				"In Slack, the ID is at the bottom of the channel details. " +
				"The Slack app must be a member of the channel, or be able to join it.",
			Placeholder: "C0123456789",
			IsRequired:  true,
			Field:       &config_sdk.Field_StringField{StringField: &config_sdk.StringField{}},
		},
		{
			Name:        emailKey,
			DisplayName: "Email",
			Description: "Email address of the person to invite. Slack sends the invitation to this address. " +
				"Set exactly one of Email or Slack User ID. A blank value is treated as not set.",
			Placeholder: "person@example.com",
			Field:       &config_sdk.Field_StringField{StringField: &config_sdk.StringField{}},
		},
		{
			Name:        userIDKey,
			DisplayName: "Slack User ID",
			Description: "Slack user ID of the person to invite, for example U0123456789. " +
				"Slack accepts it only for someone your app already knows through a channel shared with their organization; use Email otherwise. " +
				"Set exactly one of Email or Slack User ID. A blank value is treated as not set.",
			Placeholder: "U0123456789",
			Field:       &config_sdk.Field_StringField{StringField: &config_sdk.StringField{}},
		},
		{
			Name:        externalLimitedKey,
			DisplayName: "Limited access",
			Description: "When true (the default), the invited person can post in the channel but cannot invite others to it. " +
				"Set to false to let them invite others.",
			Field: &config_sdk.Field_BoolField{BoolField: &config_sdk.BoolField{DefaultValue: true}},
		},
	},
	// "Not both email and user_id" is enforced in parseInviteRequest, not
	// declared here as MUTUALLY_EXCLUSIVE. The SDK's constraint check counts an
	// empty string as present, and a C1 automation sends "" for a mapped field
	// that resolves blank, so the declared rule would reject an automation that
	// offers both fields and fills only one.
	Constraints: []*config_sdk.Constraint{
		{
			Kind:       config_sdk.ConstraintKind_CONSTRAINT_KIND_AT_LEAST_ONE,
			FieldNames: []string{emailKey, userIDKey},
		},
	},
	ReturnTypes: []*config_sdk.Field{
		{
			Name:        successKey,
			DisplayName: "Success",
			Description: "True when Slack sent the invitation, or the person is already in the channel.",
			Field:       &config_sdk.Field_BoolField{},
		},
		{
			Name:        messageKey,
			DisplayName: "Message",
			Description: "What happened, in a sentence.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        inviteIDKey,
			DisplayName: "Invite ID",
			Description: "ID of the Slack Connect invitation. Empty when the person is already in the channel.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        channelIDKey,
			DisplayName: "Channel ID",
			Description: "ID of the channel the person was invited to.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        isLegacySharedChannelKey,
			DisplayName: "Legacy shared channel",
			Description: "True when Slack reports the channel as a legacy shared channel.",
			Field:       &config_sdk.Field_BoolField{},
		},
	},
	ActionType: []v2.ActionType{
		v2.ActionType_ACTION_TYPE_DYNAMIC,
	},
}

var approveSlackConnectInviteSchema = &v2.BatonActionSchema{
	Name:        ActionApproveSlackConnectInvite,
	DisplayName: "Approve Slack Connect Invite",
	Description: "Approve a Slack Connect invitation that the invited person has already accepted. " +
		"An invitation that nobody has accepted yet cannot be approved. " +
		"Approving one again succeeds when Slack reports it as already approved. " +
		"Requirements: a paid Slack plan; the bot token has the conversations.connect:manage scope; " +
		"and the Slack app was installed by a workspace owner or admin.",
	Arguments:   inviteDecisionArguments("approve"),
	ReturnTypes: inviteDecisionReturnTypes("True when the invitation is approved, now or earlier."),
	ActionType:  []v2.ActionType{v2.ActionType_ACTION_TYPE_DYNAMIC},
}

var declineSlackConnectInviteSchema = &v2.BatonActionSchema{
	Name:        ActionDeclineSlackConnectInvite,
	DisplayName: "Decline Slack Connect Invite",
	Description: "Decline a Slack Connect invitation that is waiting for approval. " +
		"This action cannot cancel an invitation you sent that nobody has accepted yet; revoke that in Slack. " +
		"Declining one that Slack reports as no longer active fails, because it may already be approved. " +
		"Requirements: a paid Slack plan; the bot token has the conversations.connect:manage scope; " +
		"and the Slack app was installed by a workspace owner or admin.",
	Arguments:   inviteDecisionArguments("decline"),
	ReturnTypes: inviteDecisionReturnTypes("True when the invitation is declined."),
	ActionType:  []v2.ActionType{v2.ActionType_ACTION_TYPE_DYNAMIC},
}

func inviteDecisionArguments(verb string) []*config_sdk.Field {
	return []*config_sdk.Field{
		{
			Name:        inviteIDKey,
			DisplayName: "Invite ID",
			Description: fmt.Sprintf("ID of the Slack Connect invitation to %s, for example I0123456789. "+
				"The invite action returns it, and so does the list action.", verb),
			Placeholder: "I0123456789",
			IsRequired:  true,
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        targetTeamKey,
			DisplayName: "Target team",
			Description: "Slack workspace or organization ID of the other party in the invitation, for example T0123456789. " +
				"Set it when Slack asks for it. A blank value is treated as not set.",
			Placeholder: "T0123456789",
			Field:       &config_sdk.Field_StringField{},
		},
	}
}

func inviteDecisionReturnTypes(successDescription string) []*config_sdk.Field {
	return []*config_sdk.Field{
		{
			Name:        successKey,
			DisplayName: "Success",
			Description: successDescription,
			Field:       &config_sdk.Field_BoolField{},
		},
		{
			Name:        messageKey,
			DisplayName: "Message",
			Description: "What happened, in a sentence.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        inviteIDKey,
			DisplayName: "Invite ID",
			Description: "ID of the Slack Connect invitation.",
			Field:       &config_sdk.Field_StringField{},
		},
	}
}

var listSlackConnectInvitesSchema = &v2.BatonActionSchema{
	Name:        ActionListSlackConnectInvites,
	DisplayName: "List Slack Connect Invites",
	Description: "List the Slack Connect channel invitations, sent and received, that are not yet approved or declined by everyone. " +
		"Invitations to direct messages are not included. " +
		"Slack allows about one call per minute, so do not run this action often. " +
		"Requirements: the bot token has the conversations.connect:manage scope.",
	ReturnTypes: []*config_sdk.Field{
		{
			Name:        successKey,
			DisplayName: "Success",
			Description: "True when the full list was read.",
			Field:       &config_sdk.Field_BoolField{},
		},
		{
			Name:        messageKey,
			DisplayName: "Message",
			Description: "What happened, in a sentence.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        inviteIDsKey,
			DisplayName: "Invite IDs",
			Description: "IDs of the pending invitations.",
			Field:       &config_sdk.Field_StringSliceField{},
		},
		{
			Name:        countKey,
			DisplayName: "Count",
			Description: "Number of pending invitations.",
			Field:       &config_sdk.Field_IntField{},
		},
		{
			Name:        invitesJSONKey,
			DisplayName: "Invites (JSON)",
			Description: "JSON object whose invites list has one object per invitation, in the same order as Invite IDs: invite_id, channel_id, " +
				"direction, status, recipient_email, recipient_user_id, inviting_team_id, " +
				"and acceptances (accepting_team_id and approval_status).",
			Field: &config_sdk.Field_StringField{},
		},
	},
	ActionType: []v2.ActionType{v2.ActionType_ACTION_TYPE_DYNAMIC},
}

var removeUserFromChannelSchema = &v2.BatonActionSchema{
	Name:        ActionRemoveUserFromChannel,
	DisplayName: "Remove User from Channel",
	Description: "Remove one person from a Slack channel. Removing someone who is not in the channel succeeds. " +
		"It covers people who are already in the channel; it does not cancel a pending Slack Connect invitation. " +
		"Slack does not document whether this works for people outside your organization, so check the channel afterwards. " +
		"Requirements: the bot token has the channels:manage and channels:read scopes for public channels, " +
		"and groups:write and groups:read for private ones, and the Slack app is a member of the channel.",
	Arguments: []*config_sdk.Field{
		{
			Name:        channelIDKey,
			DisplayName: "Channel ID",
			Description: "ID of the Slack channel to remove the person from, for example C0123456789. " +
				"In Slack, the ID is at the bottom of the channel details.",
			Placeholder: "C0123456789",
			IsRequired:  true,
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        userIDKey,
			DisplayName: "Slack User ID",
			Description: "Slack user ID of the person to remove, for example U0123456789.",
			Placeholder: "U0123456789",
			IsRequired:  true,
			Field:       &config_sdk.Field_StringField{},
		},
	},
	ReturnTypes: []*config_sdk.Field{
		{
			Name:        successKey,
			DisplayName: "Success",
			Description: "True when Slack removed the person, or they were not in the channel.",
			Field:       &config_sdk.Field_BoolField{},
		},
		{
			Name:        messageKey,
			DisplayName: "Message",
			Description: "What happened, in a sentence.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        channelIDKey,
			DisplayName: "Channel ID",
			Description: "ID of the channel.",
			Field:       &config_sdk.Field_StringField{},
		},
		{
			Name:        userIDKey,
			DisplayName: "Slack User ID",
			Description: "Slack user ID of the person.",
			Field:       &config_sdk.Field_StringField{},
		},
	},
	ActionType: []v2.ActionType{v2.ActionType_ACTION_TYPE_DYNAMIC},
}

// ResourceActions registers the workspace-scoped actions. It runs when the
// connector is built for metadata generation too, with nil Slack clients, so
// it must not touch them; only the handlers may.
func (o *workspaceResourceType) ResourceActions(ctx context.Context, registry actions.ActionRegistry) error {
	for _, action := range []struct {
		schema  *v2.BatonActionSchema
		handler actions.ActionHandler
	}{
		{inviteExternalUserToChannelSchema, o.inviteExternalUserToChannel},
		{approveSlackConnectInviteSchema, o.approveSlackConnectInvite},
		{declineSlackConnectInviteSchema, o.declineSlackConnectInvite},
		{listSlackConnectInvitesSchema, o.listSlackConnectInvites},
		{removeUserFromChannelSchema, o.removeUserFromChannel},
	} {
		if err := registry.Register(ctx, action.schema, action.handler); err != nil {
			return fmt.Errorf("baton-slack: register %s action: %w", action.schema.GetName(), err)
		}
	}
	return nil
}

// inviteRequest is the validated input of invite_external_user_to_channel.
// Exactly one of email and userID is set.
type inviteRequest struct {
	channelID       string
	email           string
	userID          string
	externalLimited bool
}

// parseInviteRequest validates the arguments. C1 does not enforce required
// arguments, and the schema declares only "at least one of email or user_id",
// which the SDK satisfies with an empty string. So everything is checked here,
// with blank treated as not set, before any call to Slack.
func parseInviteRequest(args *structpb.Struct) (*inviteRequest, error) {
	channelID := trimmedStringArg(args, channelIDKey)
	if channelID == "" {
		return nil, invalidArgument("channel_id is required")
	}

	email := trimmedStringArg(args, emailKey)
	userID := trimmedStringArg(args, userIDKey)
	switch {
	case email != "" && userID != "":
		return nil, invalidArgument("set exactly one of email or user_id, not both")
	case email == "" && userID == "":
		return nil, invalidArgument("one of email or user_id is required")
	}

	if email != "" {
		// Accept only a bare address. ParseAddress also accepts forms such as
		// "Name <person@example.com>", which the comparison rejects. The value
		// is left out of the message so it does not end up in logs.
		addr, err := mail.ParseAddress(email)
		if err != nil || addr.Address != email {
			return nil, invalidArgument("email must be a single bare email address, such as person@example.com")
		}
	}

	// slack-go joins user IDs with commas, so a comma here would invite more
	// than one person.
	if userID != "" && strings.ContainsAny(userID, ", \t\r\n") {
		return nil, invalidArgument("user_id must be a single Slack user ID, such as U0123456789")
	}

	externalLimited, err := externalLimitedArg(args)
	if err != nil {
		return nil, err
	}

	return &inviteRequest{
		channelID:       channelID,
		email:           email,
		userID:          userID,
		externalLimited: externalLimited,
	}, nil
}

func trimmedStringArg(args *structpb.Struct, key string) string {
	value, _ := actions.GetStringArg(args, key)
	return strings.TrimSpace(value)
}

// externalLimitedArg defaults to true when the argument is absent or null, and
// accepts "true" or "false" as a string for callers outside C1 automations
// (which send a bool). Any other value is rejected rather than silently
// replaced by the default.
func externalLimitedArg(args *structpb.Struct) (bool, error) {
	value, ok := args.GetFields()[externalLimitedKey]
	if !ok || value == nil {
		return true, nil
	}
	switch kind := value.GetKind().(type) {
	case *structpb.Value_NullValue:
		return true, nil
	case *structpb.Value_BoolValue:
		return kind.BoolValue, nil
	case *structpb.Value_StringValue:
		s := strings.TrimSpace(kind.StringValue)
		if s == "" {
			return true, nil
		}
		b, err := strconv.ParseBool(s)
		if err != nil {
			return false, invalidArgument("external_limited must be true or false")
		}
		return b, nil
	default:
		return false, invalidArgument("external_limited must be true or false")
	}
}

func invalidArgument(msg string) error {
	return status.Error(codes.InvalidArgument, "baton-slack: "+msg)
}

func slackErrorCode(err error) string {
	var se slack.SlackErrorResponse
	if errors.As(err, &se) {
		return se.Err
	}
	return ""
}

// inviteExternalUserToChannel sends a Slack Connect invitation with
// conversations.inviteShared. It returns an error for every failure, because
// C1 does not treat success=false as a failed invocation. A repeat for someone
// already in the channel succeeds. A repeat while the first invitation is
// still pending sends a second invitation: Slack does not report it as a
// duplicate (seen live on a Pro workspace).
func (o *workspaceResourceType) inviteExternalUserToChannel(
	ctx context.Context,
	args *structpb.Struct,
) (*structpb.Struct, annotations.Annotations, error) {
	l := ctxzap.Extract(ctx)

	req, err := parseInviteRequest(args)
	if err != nil {
		return nil, nil, err
	}

	if o.client == nil {
		return nil, nil, errClientNotInitialized()
	}

	inviteeType := emailKey
	params := slack.InviteSharedToConversationParams{
		ChannelID:       req.channelID,
		ExternalLimited: &req.externalLimited,
	}
	if req.email != "" {
		params.Emails = []string{req.email}
	} else {
		inviteeType = userIDKey
		params.UserIDs = []string{req.userID}
	}

	// The email address is never logged.
	logFields := []zap.Field{
		zap.String(channelIDKey, req.channelID),
		zap.String("invitee_type", inviteeType),
		zap.Bool(externalLimitedKey, req.externalLimited),
	}

	inviteID, isLegacySharedChannel, err := o.client.InviteSharedToConversationContext(ctx, params)
	if slackErrorCode(err) == slackErrNotInChannel {
		l.Info("Slack app is not in the channel; joining it and retrying the Slack Connect invitation", logFields...)
		if _, _, _, joinErr := o.client.JoinConversationContext(ctx, req.channelID); joinErr != nil {
			var annos annotations.Annotations
			wrapped := joinFailureError(joinErr, req.channelID, &annos)
			return nil, annos, wrapped
		}
		inviteID, isLegacySharedChannel, err = o.client.InviteSharedToConversationContext(ctx, params)
	}

	if err != nil {
		if slackErrorCode(err) == slackErrAlreadyInChannel {
			l.Info("person is already in the channel; no Slack Connect invitation sent", logFields...)
			return actions.NewReturnValues(true,
				actions.NewStringReturnField(messageKey, fmt.Sprintf(
					"The person is already a member of channel %s. No invitation was sent.", req.channelID)),
				actions.NewStringReturnField(inviteIDKey, ""),
				actions.NewStringReturnField(channelIDKey, req.channelID),
				actions.NewBoolReturnField(isLegacySharedChannelKey, false),
			), nil, nil
		}

		// WrapError adds rate-limit annotations to annos, so call it before
		// annos is read for the return.
		var annos annotations.Annotations
		wrapped := client.WrapError(withoutResponseMessages(err), inviteFailureMessage(slackErrorCode(err), req.channelID), &annos)
		return nil, annos, wrapped
	}

	l.Info("sent Slack Connect invitation",
		append(logFields,
			zap.String(inviteIDKey, inviteID),
			zap.Bool(isLegacySharedChannelKey, isLegacySharedChannel),
		)...,
	)

	return actions.NewReturnValues(true,
		actions.NewStringReturnField(messageKey, fmt.Sprintf(
			"Slack Connect invitation sent for channel %s. The person must accept it in Slack before they can see the channel.",
			req.channelID)),
		actions.NewStringReturnField(inviteIDKey, inviteID),
		actions.NewStringReturnField(channelIDKey, req.channelID),
		actions.NewBoolReturnField(isLegacySharedChannelKey, isLegacySharedChannel),
	), nil, nil
}

// withoutResponseMessages drops the response_metadata of a Slack ok:false
// error, which WrapError would add to the message. Slack's messages can quote
// request values, such as the invitee's email address or a user ID.
func withoutResponseMessages(err error) error {
	var se slack.SlackErrorResponse
	if errors.As(err, &se) {
		return slack.SlackErrorResponse{Err: se.Err}
	}
	return err
}

// joinFailureError reports a failed conversations.join. Only the codes that
// mean the app cannot join this channel get the "add the app" advice; the rest
// (rate limits, missing channels:join, archived channel) keep their own code.
func joinFailureError(joinErr error, channelID string, annos *annotations.Annotations) error {
	switch slackErrorCode(joinErr) {
	case "method_not_supported_for_channel_type", "app_cannot_join_channel", "channel_is_limited_access", slackErrChannelNotFound:
		msg := fmt.Sprintf(
			"baton-slack: the Slack app is not a member of channel %s and could not join it. "+
				"For a private channel, a channel member must add the app to the channel first",
			channelID,
		)
		return uhttp.WrapErrors(codes.FailedPrecondition, msg, joinErr)
	}
	return client.WrapError(joinErr, fmt.Sprintf(
		"baton-slack: the Slack app is not a member of channel %s and joining it failed", channelID), annos)
}

// inviteFailureMessage describes a failed conversations.inviteShared call and,
// where there is one, the fix. The Slack error code itself stays in the
// wrapped error.
func inviteFailureMessage(slackCode string, channelID string) string {
	prefix := fmt.Sprintf("baton-slack: sending a Slack Connect invitation for channel %s failed", channelID)
	var fix string
	switch slackCode {
	case slackErrMissingScope:
		fix = "the bot token is missing the conversations.connect:write scope. Add it to the Slack app and reinstall the app"
	case "not_allowed_token_type":
		fix = "conversations.inviteShared needs a bot token. Configure the connector with the Slack app's bot token"
	case slackErrRestrictedAction, "no_external_invite_permission":
		fix = "the workspace does not allow this app to send this kind of Slack Connect invitation. " +
			"A Slack admin controls it with the workspace setting Manage permissions for inviting people to channels; " +
			"if only limited invitations are allowed, external_limited must stay true"
	case "not_paid":
		fix = "Slack Connect needs a paid Slack plan"
	case slackErrChannelNotFound:
		fix = "Slack could not find the channel. Check the channel ID. " +
			"For a private channel, a channel member must add the Slack app to it first, because the app cannot see private channels it is not in"
	case "user_not_found":
		fix = "Slack could not find that user ID. A user ID works only for a person the app already shares a channel with; invite by email instead"
	case "invalid_channel_type", "cannot_share_mandatory_channel", "cannot_share_cross_workspace_channel", "not_supported":
		fix = "this channel cannot be shared through Slack Connect. Use a regular public or private channel"
	case "connection_limit_exceeded_pending":
		fix = "Slack says a pending Slack Connect invitation blocks this one. " +
			"Wait until it is accepted or expires, then try again"
	case "channel_archived":
		fix = "the channel is archived. Unarchive it or pick another channel"
	case "invalid_email":
		fix = "Slack rejected the email address"
	case slackErrNotInChannel:
		fix = "the Slack app is still not a member of the channel after joining it. Add the app to the channel and try again"
	}
	if fix == "" {
		return prefix
	}
	return prefix + ": " + fix
}

func addRateLimit(annos *annotations.Annotations, ratelimitData *v2.RateLimitDescription) {
	if ratelimitData != nil {
		annos.WithRateLimiting(ratelimitData)
	}
}

func errClientNotInitialized() error {
	return status.Error(codes.Internal, "baton-slack: Slack client is not initialized")
}

// approveSlackConnectInvite approves an accepted invitation. Only
// already_approved counts as a repeat: invalid_action also covers invitations
// that can no longer be approved for other reasons.
func (o *workspaceResourceType) approveSlackConnectInvite(
	ctx context.Context,
	args *structpb.Struct,
) (*structpb.Struct, annotations.Annotations, error) {
	inviteID := trimmedStringArg(args, inviteIDKey)
	if inviteID == "" {
		return nil, nil, invalidArgument("invite_id is required")
	}
	if o.botClient == nil {
		return nil, nil, errClientNotInitialized()
	}

	var annos annotations.Annotations
	message := fmt.Sprintf("Slack Connect invitation %s approved.", inviteID)
	ratelimitData, err := o.botClient.ApproveSharedInvite(ctx, inviteID, trimmedStringArg(args, targetTeamKey))
	addRateLimit(&annos, ratelimitData)
	switch {
	case slackErrorCode(err) == slackErrAlreadyApproved:
		message = fmt.Sprintf("Slack Connect invitation %s was already approved.", inviteID)
	case err != nil:
		wrapped := client.WrapError(err, manageInvitesFailureMessage(
			fmt.Sprintf("approving Slack Connect invitation %s", inviteID), slackErrorCode(err)), &annos)
		return nil, annos, wrapped
	}

	ctxzap.Extract(ctx).Info("Slack Connect invitation is approved", zap.String(inviteIDKey, inviteID))
	return inviteDecisionResult(inviteID, message), annos, nil
}

// declineSlackConnectInvite declines an invitation. It fails on approval_inactive
// and inactive_invite, so declining twice fails: Slack does not say which code an
// approved invitation gets, and its pending list cannot tell approved from declined.
func (o *workspaceResourceType) declineSlackConnectInvite(
	ctx context.Context,
	args *structpb.Struct,
) (*structpb.Struct, annotations.Annotations, error) {
	inviteID := trimmedStringArg(args, inviteIDKey)
	if inviteID == "" {
		return nil, nil, invalidArgument("invite_id is required")
	}
	if o.botClient == nil {
		return nil, nil, errClientNotInitialized()
	}

	var annos annotations.Annotations
	ratelimitData, err := o.botClient.DeclineSharedInvite(ctx, inviteID, trimmedStringArg(args, targetTeamKey))
	addRateLimit(&annos, ratelimitData)
	if err != nil {
		wrapped := client.WrapError(err, manageInvitesFailureMessage(
			fmt.Sprintf("declining Slack Connect invitation %s", inviteID), slackErrorCode(err)), &annos)
		return nil, annos, wrapped
	}

	ctxzap.Extract(ctx).Info("Slack Connect invitation is declined", zap.String(inviteIDKey, inviteID))
	return inviteDecisionResult(inviteID, fmt.Sprintf("Slack Connect invitation %s declined.", inviteID)), annos, nil
}

func inviteDecisionResult(inviteID string, message string) *structpb.Struct {
	return actions.NewReturnValues(true,
		actions.NewStringReturnField(messageKey, message),
		actions.NewStringReturnField(inviteIDKey, inviteID),
	)
}

// invitesResult is invites_json. It is an object because C1 lets later automation
// steps read into a returned string only when it is a JSON object, not an array.
type invitesResult struct {
	Invites []pendingInvite `json:"invites"`
}

// pendingInvite is one element of invites_json.
type pendingInvite struct {
	InviteID        string             `json:"invite_id"`
	ChannelID       string             `json:"channel_id"`
	Direction       string             `json:"direction"`
	Status          string             `json:"status"`
	RecipientEmail  string             `json:"recipient_email"`
	RecipientUserID string             `json:"recipient_user_id"`
	InvitingTeamID  string             `json:"inviting_team_id"`
	Acceptances     []inviteAcceptance `json:"acceptances"`
}

type inviteAcceptance struct {
	AcceptingTeamID string `json:"accepting_team_id"`
	ApprovalStatus  string `json:"approval_status"`
}

// listSlackConnectInvites reads every page. A failure on any page fails the
// action, so a caller never mistakes part of the list for all of it.
func (o *workspaceResourceType) listSlackConnectInvites(
	ctx context.Context,
	_ *structpb.Struct,
) (*structpb.Struct, annotations.Annotations, error) {
	if o.botClient == nil {
		return nil, nil, errClientNotInitialized()
	}

	var annos annotations.Annotations
	inviteIDs := []string{}
	invites := []pendingInvite{}
	cursor := ""
	seen := map[string]bool{}
	var waiter pageWaiter
	for {
		page, nextCursor, ratelimitData, err := o.botClient.ListConnectInvites(ctx, cursor)
		addRateLimit(&annos, ratelimitData)
		if err != nil && cursor != "" {
			retry, waitErr := waiter.wait(ctx, err, ratelimitData)
			if waitErr != nil {
				return nil, annos, waitErr
			}
			if retry {
				continue
			}
		}
		if err != nil {
			wrapped := client.WrapError(err, manageInvitesFailureMessage("listing Slack Connect invitations", slackErrorCode(err)), &annos)
			return nil, annos, wrapped
		}
		for _, item := range page {
			if item.Invite.ID == "" {
				return nil, annos, status.Error(codes.Internal, "baton-slack: Slack returned a Slack Connect invitation without an ID")
			}
			acceptances := []inviteAcceptance{}
			for _, acceptance := range item.Acceptances {
				acceptances = append(acceptances, inviteAcceptance{
					AcceptingTeamID: acceptance.AcceptingTeam.ID,
					ApprovalStatus:  acceptance.ApprovalStatus,
				})
			}
			inviteIDs = append(inviteIDs, item.Invite.ID)
			invites = append(invites, pendingInvite{
				InviteID:        item.Invite.ID,
				ChannelID:       item.Channel.ID,
				Direction:       item.Direction,
				Status:          item.Status,
				RecipientEmail:  item.Invite.RecipientEmail,
				RecipientUserID: item.Invite.RecipientUserID,
				InvitingTeamID:  item.Invite.InvitingTeam.ID,
				Acceptances:     acceptances,
			})
		}
		if nextCursor == "" {
			break
		}
		if seen[nextCursor] {
			return nil, annos, status.Error(codes.Internal, "baton-slack: Slack returned the same page of Slack Connect invitations twice")
		}
		seen[nextCursor] = true
		cursor = nextCursor
		waiter.retries = 0
	}

	invitesJSON, err := json.Marshal(invitesResult{Invites: invites})
	if err != nil {
		return nil, annos, fmt.Errorf("baton-slack: encoding Slack Connect invitations: %w", err)
	}

	return actions.NewReturnValues(true,
		actions.NewStringReturnField(messageKey, fmt.Sprintf("Found %d pending Slack Connect invitations.", len(invites))),
		actions.NewStringListReturnField(inviteIDsKey, inviteIDs),
		actions.NewNumberReturnField(countKey, float64(len(invites))),
		actions.NewStringReturnField(invitesJSONKey, string(invitesJSON)),
	), annos, nil
}

// pageWaiter waits out rate limits between the pages of one listing, so the same
// page can be asked for again. Starting over would spend the same quota and hit
// the same limit again.
type pageWaiter struct {
	retries int
	waited  time.Duration
}

// wait reports whether it waited and the page should be retried. It does not
// wait when err is not a rate limit or the limits above are used up. The error
// is set only when ctx ends during the wait.
func (w *pageWaiter) wait(ctx context.Context, err error, ratelimitData *v2.RateLimitDescription) (bool, error) {
	var wait time.Duration
	switch {
	case ratelimitData.GetStatus() == v2.RateLimitDescription_STATUS_OVERLIMIT:
		wait = max(time.Until(ratelimitData.GetResetAt().AsTime()), 0)
	case slackErrorCode(err) == slackErrRateLimited:
		// HTTP 200 with this code has no Retry-After header.
		wait = defaultRateLimitWait
	default:
		return false, nil
	}
	if w.retries >= maxRateLimitRetries || w.waited+wait > maxRateLimitWait {
		return false, nil
	}
	w.retries++
	w.waited += wait
	if err := sleepContext(ctx, wait); err != nil {
		return false, fmt.Errorf("baton-slack: waiting for Slack's rate limit: %w", err)
	}
	return true, nil
}

func sleepContext(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// manageInvitesFailureMessage describes a failed approve, decline or list call
// and, where there is one, the fix.
func manageInvitesFailureMessage(operation string, slackCode string) string {
	var fix string
	switch slackCode {
	case slackErrMissingScope:
		fix = "the bot token is missing the conversations.connect:manage scope. Add it to the Slack app and have a workspace owner or admin reinstall the app"
	case "not_allowed_token_type":
		fix = "Slack accepts only a bot token here. Configure the connector with the Slack app's bot token"
	case slackErrRestrictedAction:
		fix = "a workspace setting does not allow this app to do that. " +
			"The app must be installed by someone who may manage Slack Connect invitations"
	case "not_paid":
		fix = "Slack Connect needs a paid Slack plan"
	case "invite_not_found":
		fix = "Slack could not find the invitation. Check the invite ID"
	case "approval_not_found":
		fix = "nothing is waiting for approval on this invitation. The invited person may not have accepted it yet"
	case slackErrApprovalInactive, slackErrInactiveInvite, "invalid_action":
		fix = "the invitation is no longer waiting for a decision. It may already be approved or declined, or it expired or was revoked. Check it in Slack"
	case "missing_target_team":
		fix = "Slack needs target_team for this invitation. Set it to the workspace or organization ID of the other party"
	}
	return failureMessage(operation, fix)
}

func failureMessage(operation string, fix string) string {
	message := "baton-slack: " + operation + " failed"
	if fix == "" {
		return message
	}
	return message + ": " + fix
}

// removeUserFromChannel removes a person with conversations.kick. No log or
// error names the person.
func (o *workspaceResourceType) removeUserFromChannel(
	ctx context.Context,
	args *structpb.Struct,
) (*structpb.Struct, annotations.Annotations, error) {
	channelID := trimmedStringArg(args, channelIDKey)
	if channelID == "" {
		return nil, nil, invalidArgument("channel_id is required")
	}
	userID := trimmedStringArg(args, userIDKey)
	if userID == "" {
		return nil, nil, invalidArgument("user_id is required")
	}
	if strings.ContainsAny(userID, ", \t\r\n") {
		return nil, nil, invalidArgument("user_id must be a single Slack user ID, such as U0123456789")
	}
	if o.botClient == nil {
		return nil, nil, errClientNotInitialized()
	}

	var annos annotations.Annotations
	message := fmt.Sprintf("The person was removed from channel %s.", channelID)
	ratelimitData, err := o.botClient.KickUser(ctx, channelID, userID)
	addRateLimit(&annos, ratelimitData)
	switch code := slackErrorCode(err); {
	case code == slackErrNotInChannel:
		if err := o.requireUserNotInChannel(ctx, channelID, userID, &annos); err != nil {
			return nil, annos, err
		}
		message = fmt.Sprintf("The person is not a member of channel %s. Nothing was changed.", channelID)
	case err != nil:
		wrapped := client.WrapError(err, removeUserFailureMessage(code, channelID), &annos)
		return nil, annos, wrapped
	}

	ctxzap.Extract(ctx).Info("removed person from channel, or they were not in it", zap.String(channelIDKey, channelID))
	return actions.NewReturnValues(true,
		actions.NewStringReturnField(messageKey, message),
		actions.NewStringReturnField(channelIDKey, channelID),
		actions.NewStringReturnField(userIDKey, userID),
	), annos, nil
}

// requireUserNotInChannel confirms a not_in_channel answer. Slack documents it on
// conversations.kick as "User was not in the channel", but other methods use it
// for an app that is not in the channel. Reading that as success would report
// access as removed when it was not. It costs one call per 999 members, only
// after a not_in_channel answer; Slack has no lookup for a single member.
func (o *workspaceResourceType) requireUserNotInChannel(ctx context.Context, channelID string, userID string, annos *annotations.Annotations) error {
	cursor := ""
	seen := map[string]bool{}
	var waiter pageWaiter
	for {
		members, nextCursor, ratelimitData, err := o.botClient.ListChannelMembers(ctx, channelID, cursor)
		addRateLimit(annos, ratelimitData)
		if err != nil && cursor != "" {
			retry, waitErr := waiter.wait(ctx, err, ratelimitData)
			if waitErr != nil {
				return waitErr
			}
			if retry {
				continue
			}
		}
		if err != nil {
			fix := ""
			if slackErrorCode(err) == slackErrMissingScope {
				fix = "the bot token is missing a scope. Add channels:read for public channels and groups:read for private channels, then reinstall the Slack app"
			}
			return client.WrapError(err, failureMessage(fmt.Sprintf(
				"confirming Slack's not_in_channel answer by reading the members of channel %s", channelID), fix), annos)
		}
		if slices.Contains(members, userID) {
			return status.Errorf(codes.FailedPrecondition,
				"baton-slack: nobody was removed from channel %s: Slack reported not_in_channel, but the person is still a member. "+
					"Add the Slack app to the channel and try again, or remove the person in Slack", channelID)
		}
		if nextCursor == "" {
			return nil
		}
		if seen[nextCursor] {
			return status.Error(codes.Internal, "baton-slack: Slack returned the same page of channel members twice")
		}
		seen[nextCursor] = true
		cursor = nextCursor
		waiter.retries = 0
	}
}

func removeUserFailureMessage(slackCode string, channelID string) string {
	var fix string
	switch slackCode {
	case slackErrMissingScope:
		fix = "the bot token is missing a scope. Add channels:manage for public channels and groups:write for private channels, then reinstall the Slack app"
	case slackErrChannelNotFound:
		fix = "Slack could not find the channel. Check the channel ID. " +
			"For a private channel, a channel member must add the Slack app to it first, because the app cannot see private channels it is not in"
	case "user_not_found":
		fix = "Slack could not find that user ID"
	case "cant_kick_self":
		fix = "the user ID belongs to the Slack app itself, which cannot remove itself"
	case "cant_kick_from_general":
		fix = "Slack does not allow removing people from the workspace's general channel"
	case slackErrRestrictedAction:
		fix = "a workspace setting does not allow this app to remove people from channels. A Slack admin controls it"
	case "leave_failed":
		fix = "Slack could not remove the person, for example because their organization requires them to stay in the channel"
	case "not_supported", "method_not_supported_for_channel_type":
		fix = "Slack does not support removing this person from this channel. " +
			"If they belong to another organization, remove them or disconnect the organization in Slack"
	}
	return failureMessage(fmt.Sprintf("removing a person from channel %s", channelID), fix)
}
