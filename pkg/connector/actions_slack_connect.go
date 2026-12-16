package connector

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"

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

// ActionInviteExternalUserToChannel sends a Slack Connect invitation. It is
// registered on the workspace resource type, not as a global action.
const ActionInviteExternalUserToChannel = "invite_external_user_to_channel"

const (
	channelIDKey             = "channel_id"
	emailKey                 = "email"
	externalLimitedKey       = "external_limited"
	inviteIDKey              = "invite_id"
	isLegacySharedChannelKey = "is_legacy_shared_channel"

	slackErrNotInChannel     = "not_in_channel"
	slackErrAlreadyInChannel = "already_in_channel"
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

// ResourceActions registers the workspace-scoped actions. It runs when the
// connector is built for metadata generation too, with a nil Slack client, so
// it must not touch o.client; only the handlers may.
func (o *workspaceResourceType) ResourceActions(ctx context.Context, registry actions.ActionRegistry) error {
	if err := registry.Register(ctx, inviteExternalUserToChannelSchema, o.inviteExternalUserToChannel); err != nil {
		return fmt.Errorf("baton-slack: register %s action: %w", ActionInviteExternalUserToChannel, err)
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
		return nil, nil, status.Error(codes.Internal, "baton-slack: Slack client is not initialized")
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
// request values, and the invite request carries the invitee's email address.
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
	case "method_not_supported_for_channel_type", "app_cannot_join_channel", "channel_is_limited_access", "channel_not_found":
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
	case "missing_scope":
		fix = "the bot token is missing the conversations.connect:write scope. Add it to the Slack app and reinstall the app"
	case "not_allowed_token_type":
		fix = "conversations.inviteShared needs a bot token. Configure the connector with the Slack app's bot token"
	case "restricted_action", "no_external_invite_permission":
		fix = "the workspace does not allow this app to send this kind of Slack Connect invitation. " +
			"A Slack admin controls it with the workspace setting Manage permissions for inviting people to channels; " +
			"if only limited invitations are allowed, external_limited must stay true"
	case "not_paid":
		fix = "Slack Connect needs a paid Slack plan"
	case "channel_not_found":
		fix = "Slack could not find the channel. Check the channel ID. " +
			"For a private channel, a channel member must add the Slack app to it first, because the app cannot see private channels it is not in"
	case "user_not_found":
		fix = "Slack could not find that user ID. A user ID works only for a person the app already shares a channel with; invite by email instead"
	case "invalid_channel_type", "cannot_share_mandatory_channel", "cannot_share_cross_workspace_channel", "not_supported":
		fix = "this channel cannot be shared through Slack Connect. Use a regular public or private channel"
	case "connection_limit_exceeded_pending":
		fix = "the channel already has a pending Slack Connect invitation, and Slack allows one at a time. " +
			"If this request was retried, the first attempt may already have sent the invitation"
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
