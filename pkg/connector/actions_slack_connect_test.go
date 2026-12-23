package connector

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	config_sdk "github.com/conductorone/baton-sdk/pb/c1/config/v1"
	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/actions"
	"github.com/conductorone/baton-slack/pkg/connector/client"
	"github.com/slack-go/slack"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	methodInviteShared = "conversations.inviteShared"
	methodJoin         = "conversations.join"

	okInviteResponse = `{"ok": true, "invite_id": "I0123", "is_legacy_shared_channel": false}`
	okJoinResponse   = `{"ok": true, "channel": {"id": "C0123"}}`

	// rateLimitedResponse makes the fake server answer HTTP 429 with a
	// Retry-After header, which slack-go returns as *slack.RateLimitedError.
	rateLimitedResponse = "HTTP 429"
	// rateLimitedNowResponse is the same with a Retry-After of zero seconds.
	rateLimitedNowResponse = "HTTP 429 now"
	// rateLimitedLongResponse asks for a wait of an hour.
	rateLimitedLongResponse = "HTTP 429 long"
)

func slackError(code string) string {
	return `{"ok": false, "error": "` + code + `"}`
}

// slackCall is one request the fake Slack server received.
type slackCall struct {
	method string
	form   url.Values
	auth   string
}

// fakeSlack serves Slack Web API methods from queued responses and records
// every call in order. A method with no queued response left fails the test.
type fakeSlack struct {
	t         *testing.T
	mu        sync.Mutex
	responses map[string][]string
	calls     []slackCall
}

func (f *fakeSlack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := strings.TrimPrefix(r.URL.Path, "/")
	if err := r.ParseForm(); err != nil {
		f.t.Errorf("parse form for %s: %v", method, err)
	}

	f.mu.Lock()
	f.calls = append(f.calls, slackCall{method: method, form: r.PostForm, auth: r.Header.Get("Authorization")})
	queue := f.responses[method]
	body := slackError("unexpected_call")
	if len(queue) == 0 {
		f.t.Errorf("unexpected call to %s", method)
	} else {
		body = queue[0]
		f.responses[method] = queue[1:]
	}
	f.mu.Unlock()

	if retryAfter, ok := map[string]string{
		rateLimitedResponse: "30", rateLimitedNowResponse: "0", rateLimitedLongResponse: "3600",
	}[body]; ok {
		w.Header().Set("Retry-After", retryAfter)
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func (f *fakeSlack) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rv := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		rv = append(rv, c.method)
	}
	return rv
}

func (f *fakeSlack) call(i int) slackCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.calls) {
		f.t.Fatalf("want at least %d calls, got %d", i+1, len(f.calls))
	}
	return f.calls[i]
}

// newFakeSlackWorkspace returns a workspace builder whose Slack client talks to
// a fake server answering with responses, keyed by Slack method.
func newFakeSlackWorkspace(t *testing.T, responses map[string][]string) (*workspaceResourceType, *fakeSlack) {
	t.Helper()
	fake := &fakeSlack{t: t, responses: responses}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	slackClient := slack.New("test-token", slack.OptionAPIURL(server.URL+"/"))
	botClient, err := client.NewBotClient(server.Client(), "test-token", server.URL+"/")
	if err != nil {
		t.Fatalf("NewBotClient: %v", err)
	}
	return workspaceBuilder(slackClient, nil, botClient, false), fake
}

func inviteArgs(t *testing.T, fields map[string]any) *structpb.Struct {
	t.Helper()
	args, err := structpb.NewStruct(fields)
	if err != nil {
		t.Fatalf("NewStruct: %v", err)
	}
	return args
}

func assertMethods(t *testing.T, fake *fakeSlack, want ...string) {
	t.Helper()
	got := fake.methods()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Slack calls = %v, want %v", got, want)
	}
}

func assertCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("want a %v error, got nil", want)
	}
	if got := status.Code(err); got != want {
		t.Fatalf("status code = %v, want %v (error: %v)", got, want, err)
	}
}

func assertFormValue(t *testing.T, form url.Values, key string, want string) {
	t.Helper()
	if _, ok := form[key]; !ok {
		t.Errorf("form has no %q, want %q", key, want)
		return
	}
	if got := form.Get(key); got != want {
		t.Errorf("form %q = %q, want %q", key, got, want)
	}
}

func assertNoFormValue(t *testing.T, form url.Values, key string) {
	t.Helper()
	if _, ok := form[key]; ok {
		t.Errorf("form has %q = %q, want it absent", key, form.Get(key))
	}
}

func assertResult(t *testing.T, result *structpb.Struct, inviteID string, channelID string, isLegacy bool) {
	t.Helper()
	if result == nil {
		t.Fatal("result is nil")
	}
	if got, ok := actions.GetBoolArg(result, successKey); !ok || !got {
		t.Errorf("success = %v (present %v), want true", got, ok)
	}
	if got, ok := actions.GetStringArg(result, messageKey); !ok || got == "" {
		t.Error("message is missing or empty")
	}
	if got, ok := actions.GetStringArg(result, inviteIDKey); !ok || got != inviteID {
		t.Errorf("invite_id = %q (present %v), want %q", got, ok, inviteID)
	}
	if got, ok := actions.GetStringArg(result, channelIDKey); !ok || got != channelID {
		t.Errorf("channel_id = %q (present %v), want %q", got, ok, channelID)
	}
	if got, ok := actions.GetBoolArg(result, isLegacySharedChannelKey); !ok || got != isLegacy {
		t.Errorf("is_legacy_shared_channel = %v (present %v), want %v", got, ok, isLegacy)
	}
}

func TestInviteExternalUser_ByEmail(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {okInviteResponse},
	})

	result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: " C0123 ",
		emailKey:     " person@example.com ",
	}))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}

	assertMethods(t, fake, methodInviteShared)
	form := fake.call(0).form
	assertFormValue(t, form, "channel", "C0123")
	assertFormValue(t, form, "emails", "person@example.com")
	assertFormValue(t, form, "external_limited", "true")
	assertNoFormValue(t, form, "user_ids")
	assertResult(t, result, "I0123", "C0123", false)
}

func TestInviteExternalUser_ByUserIDNotLimited(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {`{"ok": true, "invite_id": "I0456", "is_legacy_shared_channel": true}`},
	})

	result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey:       "C0123",
		userIDKey:          "U0456",
		externalLimitedKey: false,
	}))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}

	assertMethods(t, fake, methodInviteShared)
	form := fake.call(0).form
	assertFormValue(t, form, "channel", "C0123")
	assertFormValue(t, form, "user_ids", "U0456")
	assertFormValue(t, form, "external_limited", "false")
	assertNoFormValue(t, form, "emails")
	assertResult(t, result, "I0456", "C0123", true)
}

func TestInviteExternalUser_ExternalLimitedValues(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "null defaults to true", value: nil, want: "true"},
		{name: "bool true", value: true, want: "true"},
		{name: "string false", value: "false", want: "false"},
		{name: "empty string defaults to true", value: "", want: "true"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{
				methodInviteShared: {okInviteResponse},
			})
			_, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
				channelIDKey:       "C0123",
				emailKey:           "person@example.com",
				externalLimitedKey: tc.value,
			}))
			if err != nil {
				t.Fatalf("invite: %v", err)
			}
			assertFormValue(t, fake.call(0).form, "external_limited", tc.want)
		})
	}
}

// Invalid input must fail before any call to Slack.
func TestInviteExternalUser_InvalidArguments(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "both email and user_id", args: map[string]any{
			channelIDKey: "C0123", emailKey: "person@example.com", userIDKey: "U0456",
		}},
		{name: "neither email nor user_id", args: map[string]any{
			channelIDKey: "C0123",
		}},
		{name: "blank email and user_id", args: map[string]any{
			channelIDKey: "C0123", emailKey: " ", userIDKey: "",
		}},
		{name: "missing channel_id", args: map[string]any{
			emailKey: "person@example.com",
		}},
		{name: "blank channel_id", args: map[string]any{
			channelIDKey: "  ", emailKey: "person@example.com",
		}},
		{name: "malformed email", args: map[string]any{
			channelIDKey: "C0123", emailKey: "not-an-email",
		}},
		{name: "email with display name", args: map[string]any{
			channelIDKey: "C0123", emailKey: "Person <person@example.com>",
		}},
		{name: "two emails", args: map[string]any{
			channelIDKey: "C0123", emailKey: "a@example.com,b@example.com",
		}},
		{name: "two user IDs", args: map[string]any{
			channelIDKey: "C0123", userIDKey: "U0456,U0789",
		}},
		{name: "external_limited not a bool", args: map[string]any{
			channelIDKey: "C0123", emailKey: "person@example.com", externalLimitedKey: 1,
		}},
		{name: "external_limited unparsable string", args: map[string]any{
			channelIDKey: "C0123", emailKey: "person@example.com", externalLimitedKey: "maybe",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{})
			result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, tc.args))
			assertCode(t, err, codes.InvalidArgument)
			if result != nil {
				t.Errorf("result = %v, want nil", result)
			}
			assertMethods(t, fake)
		})
	}
}

func TestInviteExternalUser_NilArgs(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{})
	_, _, err := ws.inviteExternalUserToChannel(context.Background(), nil)
	assertCode(t, err, codes.InvalidArgument)
	assertMethods(t, fake)
}

func TestInviteExternalUser_AlreadyInChannel(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {slackError("already_in_channel")},
	})

	result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		emailKey:     "person@example.com",
	}))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	assertMethods(t, fake, methodInviteShared)
	assertResult(t, result, "", "C0123", false)
}

// C1 can re-issue an invocation after a transport error. A repeat for someone
// who is now in the channel must succeed, not fail.
func TestInviteExternalUser_RunTwice(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {okInviteResponse, slackError("already_in_channel")},
	})
	args := inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		emailKey:     "person@example.com",
	})

	first, _, err := ws.inviteExternalUserToChannel(context.Background(), args)
	if err != nil {
		t.Fatalf("first invite: %v", err)
	}
	assertResult(t, first, "I0123", "C0123", false)

	second, _, err := ws.inviteExternalUserToChannel(context.Background(), args)
	if err != nil {
		t.Fatalf("second invite: %v", err)
	}
	assertResult(t, second, "", "C0123", false)
	assertMethods(t, fake, methodInviteShared, methodInviteShared)
}

func TestInviteExternalUser_NotInChannelJoinsAndRetries(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {slackError("not_in_channel"), okInviteResponse},
		methodJoin:         {okJoinResponse},
	})

	result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		emailKey:     "person@example.com",
	}))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}

	assertMethods(t, fake, methodInviteShared, methodJoin, methodInviteShared)
	assertFormValue(t, fake.call(1).form, "channel", "C0123")
	retry := fake.call(2).form
	assertFormValue(t, retry, "channel", "C0123")
	assertFormValue(t, retry, "emails", "person@example.com")
	assertFormValue(t, retry, "external_limited", "true")
	assertResult(t, result, "I0123", "C0123", false)
}

func TestInviteExternalUser_NotInChannelJoinFails(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {slackError("not_in_channel")},
		methodJoin:         {slackError("method_not_supported_for_channel_type")},
	})

	result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		emailKey:     "person@example.com",
	}))
	assertCode(t, err, codes.FailedPrecondition)
	if result != nil {
		t.Errorf("result = %v, want nil", result)
	}
	if !strings.Contains(err.Error(), "not a member of channel C0123") {
		t.Errorf("error %q does not say the app is not a member of the channel", err)
	}
	// The invite is not retried after a failed join.
	assertMethods(t, fake, methodInviteShared, methodJoin)
}

// Join failures that do not mean "the app cannot join this channel" keep their
// own code, so a rate limit stays retryable and a missing channels:join scope
// is reported as a permission problem, not as a private channel.
func TestInviteExternalUser_NotInChannelJoinFailsOtherReasons(t *testing.T) {
	tests := []struct {
		name          string
		joinResponse  string
		want          codes.Code
		wantRateLimit bool
	}{
		{name: "rate limited", joinResponse: rateLimitedResponse, want: codes.Unavailable, wantRateLimit: true},
		{name: "missing_scope", joinResponse: slackError("missing_scope"), want: codes.PermissionDenied},
		{name: "is_archived", joinResponse: slackError("is_archived"), want: codes.FailedPrecondition},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{
				methodInviteShared: {slackError("not_in_channel")},
				methodJoin:         {tc.joinResponse},
			})

			result, annos, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
				channelIDKey: "C0123",
				emailKey:     "person@example.com",
			}))
			assertCode(t, err, tc.want)
			if result != nil {
				t.Errorf("result = %v, want nil", result)
			}
			if strings.Contains(err.Error(), "private channel") {
				t.Errorf("error %q gives the private-channel advice for a %s join failure", err, tc.name)
			}
			if got := client.IsRateLimited(&annos); got != tc.wantRateLimit {
				t.Errorf("rate-limit annotation = %v, want %v", got, tc.wantRateLimit)
			}
			assertMethods(t, fake, methodInviteShared, methodJoin)
		})
	}
}

// A second not_in_channel after a successful join is an error, and the invite
// is not retried again.
func TestInviteExternalUser_NotInChannelAfterJoin(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {slackError("not_in_channel"), slackError("not_in_channel")},
		methodJoin:         {okJoinResponse},
	})

	_, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		userIDKey:    "U0456",
	}))
	assertCode(t, err, codes.FailedPrecondition)
	assertMethods(t, fake, methodInviteShared, methodJoin, methodInviteShared)
}

func TestInviteExternalUser_SlackErrors(t *testing.T) {
	tests := []struct {
		slackCode   string
		want        codes.Code
		wantMessage string
	}{
		{slackCode: "restricted_action", want: codes.PermissionDenied, wantMessage: "Manage permissions for inviting people to channels"},
		{slackCode: "missing_scope", want: codes.PermissionDenied, wantMessage: "conversations.connect:write"},
		{slackCode: "not_paid", want: codes.FailedPrecondition, wantMessage: "paid Slack plan"},
		{slackCode: "channel_not_found", want: codes.NotFound, wantMessage: "add the Slack app to it first"},
		{slackCode: "user_not_found", want: codes.NotFound, wantMessage: "invite by email instead"},
		{slackCode: "invalid_email", want: codes.InvalidArgument, wantMessage: "email address"},
		{slackCode: "connection_limit_exceeded_pending", want: codes.FailedPrecondition, wantMessage: "pending Slack Connect invitation blocks this one"},
	}
	for _, tc := range tests {
		t.Run(tc.slackCode, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{
				methodInviteShared: {slackError(tc.slackCode)},
			})
			result, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
				channelIDKey: "C0123",
				emailKey:     "person@example.com",
			}))
			assertCode(t, err, tc.want)
			if result != nil {
				t.Errorf("result = %v, want nil", result)
			}
			if !strings.Contains(err.Error(), tc.wantMessage) {
				t.Errorf("error %q does not contain %q", err, tc.wantMessage)
			}
			if !strings.Contains(err.Error(), tc.slackCode) {
				t.Errorf("error %q does not carry the Slack code %q", err, tc.slackCode)
			}
			if strings.Contains(err.Error(), "person@example.com") {
				t.Errorf("error %q contains the email address", err)
			}
			assertMethods(t, fake, methodInviteShared)
		})
	}
}

// Slack's response_metadata messages can quote the request, so they must not
// carry the invitee's email address into the returned error.
func TestInviteExternalUser_ErrorDropsResponseMessages(t *testing.T) {
	ws, _ := newFakeSlackWorkspace(t, map[string][]string{
		methodInviteShared: {`{"ok": false, "error": "invalid_email", ` +
			`"response_metadata": {"messages": ["[ERROR] invalid email: person@example.com"]}}`},
	})

	_, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		emailKey:     "person@example.com",
	}))
	assertCode(t, err, codes.InvalidArgument)
	if strings.Contains(err.Error(), "person@example.com") {
		t.Errorf("error %q contains the email address", err)
	}
	if !strings.Contains(err.Error(), "invalid_email") {
		t.Errorf("error %q does not carry the Slack code", err)
	}
}

func TestInviteExternalUser_NilClient(t *testing.T) {
	ws := workspaceBuilder(nil, nil, nil, false)
	_, _, err := ws.inviteExternalUserToChannel(context.Background(), inviteArgs(t, map[string]any{
		channelIDKey: "C0123",
		emailKey:     "person@example.com",
	}))
	assertCode(t, err, codes.Internal)
}

// recordingRegistry is an actions.ActionRegistry that records what was
// registered.
type recordingRegistry struct {
	schemas  []*v2.BatonActionSchema
	handlers []actions.ActionHandler
}

func (r *recordingRegistry) Register(_ context.Context, schema *v2.BatonActionSchema, handler actions.ActionHandler) error {
	r.schemas = append(r.schemas, schema)
	r.handlers = append(r.handlers, handler)
	return nil
}

func (r *recordingRegistry) RegisterAction(ctx context.Context, _ string, schema *v2.BatonActionSchema, handler actions.ActionHandler) error {
	return r.Register(ctx, schema, handler)
}

func assertSlackConnectSchemas(t *testing.T, schemas []*v2.BatonActionSchema) {
	t.Helper()
	var got []string
	for _, schema := range schemas {
		got = append(got, schema.GetName())
	}
	slices.Sort(got)
	want := []string{
		"approve_slack_connect_invite",
		"decline_slack_connect_invite",
		"invite_external_user_to_channel",
		"list_slack_connect_invites",
		"remove_user_from_channel",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("workspace actions = %v, want %v", got, want)
	}
}

func TestWorkspaceResourceActions_RegistersActions(t *testing.T) {
	registry := &recordingRegistry{}
	if err := workspaceBuilder(nil, nil, nil, false).ResourceActions(context.Background(), registry); err != nil {
		t.Fatalf("ResourceActions: %v", err)
	}
	assertSlackConnectSchemas(t, registry.schemas)
	for i, schema := range registry.schemas {
		if registry.handlers[i] == nil {
			t.Errorf("%s: handler is nil", schema.GetName())
		}
		gotTypes := schema.GetActionType()
		if len(gotTypes) != 1 || gotTypes[0] != v2.ActionType_ACTION_TYPE_DYNAMIC {
			t.Errorf("%s: action types = %v, want [ACTION_TYPE_DYNAMIC]", schema.GetName(), gotTypes)
		}
	}
	schema := registry.schemas[0]
	// Only AT_LEAST_ONE is declared. "Not both" lives in the handler, because
	// the SDK counts "" as present and C1 sends "" for a blank mapped field.
	constraints := schema.GetConstraints()
	if len(constraints) != 1 {
		t.Fatalf("constraints = %v, want one AT_LEAST_ONE over email and user_id", constraints)
	}
	if constraints[0].GetKind() != config_sdk.ConstraintKind_CONSTRAINT_KIND_AT_LEAST_ONE {
		t.Errorf("constraint kind = %v, want CONSTRAINT_KIND_AT_LEAST_ONE", constraints[0].GetKind())
	}
	if got := constraints[0].GetFieldNames(); len(got) != 2 || got[0] != emailKey || got[1] != userIDKey {
		t.Errorf("constraint fields = %v, want [%s %s]", got, emailKey, userIDKey)
	}
}

// Metadata generation builds the connector from a zero-value Slack{}, so
// ResourceActions runs with a nil Slack client and must not use it.
func TestWorkspaceResourceActions_NilClientWithSDKRegistry(t *testing.T) {
	ctx := context.Background()
	manager := actions.NewActionManager(ctx)
	registry, err := manager.GetTypeRegistry(ctx, resourceTypeWorkspace.Id)
	if err != nil {
		t.Fatalf("GetTypeRegistry: %v", err)
	}
	if err := workspaceBuilder(nil, nil, nil, false).ResourceActions(ctx, registry); err != nil {
		t.Fatalf("ResourceActions: %v", err)
	}

	schemas, _, err := manager.ListActionSchemas(ctx, resourceTypeWorkspace.Id)
	if err != nil {
		t.Fatalf("ListActionSchemas: %v", err)
	}
	assertSlackConnectSchemas(t, schemas)
	for _, schema := range schemas {
		if got := schema.GetResourceTypeId(); got != resourceTypeWorkspace.Id {
			t.Errorf("%s: schema resource type = %q, want %q", schema.GetName(), got, resourceTypeWorkspace.Id)
		}
	}
}

// invokeThroughSDK registers the workspace actions with the SDK's real action
// manager and invokes the invite through it, so the SDK's schema constraint
// check runs before the handler, as it does when C1 runs the action. A handler
// error comes back as status FAILED with the error text in the result's
// "error" field; a constraint failure comes back as the returned error.
func invokeThroughSDK(t *testing.T, ws *workspaceResourceType, args *structpb.Struct) (v2.BatonActionStatus, *structpb.Struct, error) {
	t.Helper()
	ctx := context.Background()
	manager := actions.NewActionManager(ctx)
	registry, err := manager.GetTypeRegistry(ctx, resourceTypeWorkspace.Id)
	if err != nil {
		t.Fatalf("GetTypeRegistry: %v", err)
	}
	if err := ws.ResourceActions(ctx, registry); err != nil {
		t.Fatalf("ResourceActions: %v", err)
	}
	_, st, rv, _, err := manager.InvokeActionWithWait(ctx, ActionInviteExternalUserToChannel, resourceTypeWorkspace.Id, args, 10*time.Second)
	return st, rv, err
}

// An automation that maps both email and user_id sends "" for the one that
// resolves blank. The SDK must let that through and the handler must use the
// other one.
func TestInviteExternalUser_SDKPath_BlankOtherArgumentSucceeds(t *testing.T) {
	tests := []struct {
		name      string
		args      map[string]any
		wantKey   string
		wantValue string
		absentKey string
	}{
		{
			name:      "email set, user_id blank",
			args:      map[string]any{channelIDKey: "C0123", emailKey: "person@example.com", userIDKey: ""},
			wantKey:   "emails",
			wantValue: "person@example.com",
			absentKey: "user_ids",
		},
		{
			name:      "user_id set, email blank",
			args:      map[string]any{channelIDKey: "C0123", emailKey: "", userIDKey: "U0456"},
			wantKey:   "user_ids",
			wantValue: "U0456",
			absentKey: "emails",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{
				methodInviteShared: {okInviteResponse},
			})

			st, rv, err := invokeThroughSDK(t, ws, inviteArgs(t, tc.args))
			if err != nil {
				t.Fatalf("invoke: %v", err)
			}
			if st != v2.BatonActionStatus_BATON_ACTION_STATUS_COMPLETE {
				t.Fatalf("status = %v, want COMPLETE (result %v)", st, rv)
			}

			assertMethods(t, fake, methodInviteShared)
			form := fake.call(0).form
			assertFormValue(t, form, "channel", "C0123")
			assertFormValue(t, form, tc.wantKey, tc.wantValue)
			assertNoFormValue(t, form, tc.absentKey)
			assertResult(t, rv, "I0123", "C0123", false)
		})
	}
}

// With the exclusive rule left out of the schema, the SDK passes these through
// and the handler rejects them before any call to Slack.
func TestInviteExternalUser_SDKPath_HandlerRejects(t *testing.T) {
	tests := []struct {
		name    string
		args    map[string]any
		wantMsg string
	}{
		{
			name:    "both email and user_id set",
			args:    map[string]any{channelIDKey: "C0123", emailKey: "person@example.com", userIDKey: "U0456"},
			wantMsg: "set exactly one of email or user_id, not both",
		},
		{
			name:    "both email and user_id blank",
			args:    map[string]any{channelIDKey: "C0123", emailKey: "", userIDKey: ""},
			wantMsg: "one of email or user_id is required",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{})

			st, rv, err := invokeThroughSDK(t, ws, inviteArgs(t, tc.args))
			if err != nil {
				t.Fatalf("invoke returned %v; want the SDK to pass the arguments to the handler", err)
			}
			if st != v2.BatonActionStatus_BATON_ACTION_STATUS_FAILED {
				t.Fatalf("status = %v, want FAILED (result %v)", st, rv)
			}
			got, _ := actions.GetStringArg(rv, "error")
			if !strings.Contains(got, "code = InvalidArgument") || !strings.Contains(got, tc.wantMsg) {
				t.Errorf("error = %q, want an InvalidArgument error containing %q", got, tc.wantMsg)
			}
			assertMethods(t, fake)
		})
	}
}

// With neither argument present, the SDK's AT_LEAST_ONE check rejects the
// request before the handler runs.
func TestInviteExternalUser_SDKPath_NeitherArgumentPresent(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{})

	st, _, err := invokeThroughSDK(t, ws, inviteArgs(t, map[string]any{channelIDKey: "C0123"}))
	assertCode(t, err, codes.InvalidArgument)
	if !strings.Contains(err.Error(), "at least one required") {
		t.Errorf("error = %v, want the SDK's at-least-one constraint error", err)
	}
	if st != v2.BatonActionStatus_BATON_ACTION_STATUS_FAILED {
		t.Errorf("status = %v, want FAILED", st)
	}
	assertMethods(t, fake)
}
