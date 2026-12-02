package connector

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/actions"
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
)

func slackError(code string) string {
	return `{"ok": false, "error": "` + code + `"}`
}

// slackCall is one request the fake Slack server received.
type slackCall struct {
	method string
	form   url.Values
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
	f.calls = append(f.calls, slackCall{method: method, form: r.PostForm})
	queue := f.responses[method]
	body := slackError("unexpected_call")
	if len(queue) == 0 {
		f.t.Errorf("unexpected call to %s", method)
	} else {
		body = queue[0]
		f.responses[method] = queue[1:]
	}
	f.mu.Unlock()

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
	return workspaceBuilder(slackClient, nil, false), fake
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
		{slackCode: "restricted_action", want: codes.PermissionDenied, wantMessage: "Slack Connect settings"},
		{slackCode: "missing_scope", want: codes.PermissionDenied, wantMessage: "conversations.connect:write"},
		{slackCode: "not_paid", want: codes.FailedPrecondition, wantMessage: "paid Slack plan"},
		{slackCode: "channel_not_found", want: codes.NotFound, wantMessage: "Check the channel ID"},
		{slackCode: "invalid_email", want: codes.InvalidArgument, wantMessage: "email address"},
		{slackCode: "connection_limit_exceeded_pending", want: codes.FailedPrecondition, wantMessage: "C0123"},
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

func TestInviteExternalUser_NilClient(t *testing.T) {
	ws := workspaceBuilder(nil, nil, false)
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

func TestWorkspaceResourceActions_RegistersInvite(t *testing.T) {
	registry := &recordingRegistry{}
	if err := workspaceBuilder(nil, nil, false).ResourceActions(context.Background(), registry); err != nil {
		t.Fatalf("ResourceActions: %v", err)
	}
	if len(registry.schemas) != 1 {
		t.Fatalf("registered %d schemas, want 1", len(registry.schemas))
	}
	schema := registry.schemas[0]
	if schema.GetName() != ActionInviteExternalUserToChannel {
		t.Errorf("schema name = %q, want %q", schema.GetName(), ActionInviteExternalUserToChannel)
	}
	if registry.handlers[0] == nil {
		t.Error("handler is nil")
	}
	gotTypes := schema.GetActionType()
	if len(gotTypes) != 1 || gotTypes[0] != v2.ActionType_ACTION_TYPE_DYNAMIC {
		t.Errorf("action types = %v, want [ACTION_TYPE_DYNAMIC]", gotTypes)
	}
	if len(schema.GetConstraints()) != 2 {
		t.Errorf("constraints = %d, want 2", len(schema.GetConstraints()))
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
	if err := workspaceBuilder(nil, nil, false).ResourceActions(ctx, registry); err != nil {
		t.Fatalf("ResourceActions: %v", err)
	}

	schemas, _, err := manager.ListActionSchemas(ctx, resourceTypeWorkspace.Id)
	if err != nil {
		t.Fatalf("ListActionSchemas: %v", err)
	}
	if len(schemas) != 1 || schemas[0].GetName() != ActionInviteExternalUserToChannel {
		t.Fatalf("workspace action schemas = %v, want only %s", schemas, ActionInviteExternalUserToChannel)
	}
	if got := schemas[0].GetResourceTypeId(); got != resourceTypeWorkspace.Id {
		t.Errorf("schema resource type = %q, want %q", got, resourceTypeWorkspace.Id)
	}
}
