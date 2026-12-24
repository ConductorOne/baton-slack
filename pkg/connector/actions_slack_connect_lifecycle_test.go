package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/conductorone/baton-sdk/pkg/actions"
	"github.com/conductorone/baton-slack/pkg/connector/client"
	"github.com/slack-go/slack"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	methodApprove = "conversations.approveSharedInvite"
	methodDecline = "conversations.declineSharedInvite"
	methodList    = "conversations.listConnectInvites"
	methodKick    = "conversations.kick"
	methodMembers = "conversations.members"

	okResponse     = `{"ok": true}`
	okKickResponse = `{"ok": true, "errors": {}}`
)

func assertSuccess(t *testing.T, result *structpb.Struct, err error, want map[string]string) {
	t.Helper()
	if err != nil {
		t.Fatalf("action failed: %v", err)
	}
	if ok, _ := actions.GetBoolArg(result, successKey); !ok {
		t.Errorf("success is not true: %v", result)
	}
	for key, value := range want {
		if got, _ := actions.GetStringArg(result, key); !strings.Contains(got, value) {
			t.Errorf("%s = %q, want it to contain %q", key, got, value)
		}
	}
}

func assertFailure(t *testing.T, result *structpb.Struct, err error, code codes.Code, message string) {
	t.Helper()
	assertCode(t, err, code)
	if result != nil {
		t.Errorf("result = %v, want nil on failure", result)
	}
	if !strings.Contains(err.Error(), message) {
		t.Errorf("error = %q, want it to contain %q", err, message)
	}
}

func TestInviteDecision_Request(t *testing.T) {
	for _, action := range []struct {
		method  string
		handler func(*workspaceResourceType) actions.ActionHandler
		message string
	}{
		{methodApprove, func(ws *workspaceResourceType) actions.ActionHandler { return ws.approveSlackConnectInvite }, "approved"},
		{methodDecline, func(ws *workspaceResourceType) actions.ActionHandler { return ws.declineSlackConnectInvite }, "declined"},
	} {
		t.Run(action.method, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{action.method: {okResponse, okResponse}})

			result, _, err := action.handler(ws)(context.Background(), inviteArgs(t, map[string]any{
				inviteIDKey: " I0123 ", targetTeamKey: " T0456 ",
			}))
			assertSuccess(t, result, err, map[string]string{inviteIDKey: "I0123", messageKey: action.message})
			call := fake.call(0)
			assertFormValue(t, call.form, "invite_id", "I0123")
			assertFormValue(t, call.form, "target_team", "T0456")
			if call.auth != "Bearer test-token" {
				t.Errorf("Authorization = %q, want the bot token", call.auth)
			}

			result, _, err = action.handler(ws)(context.Background(), inviteArgs(t, map[string]any{
				inviteIDKey: "I0123", targetTeamKey: " ",
			}))
			assertSuccess(t, result, err, nil)
			assertNoFormValue(t, fake.call(1).form, "target_team")
			assertMethods(t, fake, action.method, action.method)
		})
	}
}

// C1 can send the same invocation again after a transport error, so a repeat
// succeeds when Slack's code proves the work is done. Any other code must fail:
// a decline must not report success for an invitation that may be approved.
func TestInviteDecision_SlackErrors(t *testing.T) {
	approve := func(ws *workspaceResourceType) actions.ActionHandler { return ws.approveSlackConnectInvite }
	decline := func(ws *workspaceResourceType) actions.ActionHandler { return ws.declineSlackConnectInvite }
	tests := []struct {
		name      string
		method    string
		handler   func(*workspaceResourceType) actions.ActionHandler
		slackCode string
		wantCode  codes.Code // codes.OK means the action succeeds.
		message   string
	}{
		{"approve twice", methodApprove, approve, "already_approved", codes.OK, "already approved"},
		{"approve no longer valid", methodApprove, approve, "invalid_action", codes.FailedPrecondition, "no longer waiting for a decision"},
		{"approve inactive", methodApprove, approve, "approval_inactive", codes.FailedPrecondition, "no longer waiting for a decision"},
		{"approve revoked", methodApprove, approve, "inactive_invite", codes.FailedPrecondition, "no longer waiting for a decision"},
		{"approve unknown ID", methodApprove, approve, "invite_not_found", codes.NotFound, "Check the invite ID"},
		{"approve not accepted yet", methodApprove, approve, "approval_not_found", codes.NotFound, "may not have accepted"},
		{"approve needs target team", methodApprove, approve, "missing_target_team", codes.InvalidArgument, "target_team"},
		{"approve missing scope", methodApprove, approve, "missing_scope", codes.PermissionDenied, "conversations.connect:manage"},
		{"decline twice", methodDecline, decline, "approval_inactive", codes.FailedPrecondition, "may already be approved"},
		{"decline revoked", methodDecline, decline, "inactive_invite", codes.FailedPrecondition, "may already be approved"},
		{"decline unknown ID", methodDecline, decline, "invite_not_found", codes.NotFound, "Check the invite ID"},
		{"decline not accepted yet", methodDecline, decline, "approval_not_found", codes.NotFound, "may not have accepted"},
		{"decline missing scope", methodDecline, decline, "missing_scope", codes.PermissionDenied, "conversations.connect:manage"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, map[string][]string{tc.method: {slackError(tc.slackCode)}})
			result, _, err := tc.handler(ws)(context.Background(), inviteArgs(t, map[string]any{inviteIDKey: "I0123"}))
			if tc.wantCode == codes.OK {
				assertSuccess(t, result, err, map[string]string{inviteIDKey: "I0123", messageKey: tc.message})
			} else {
				assertFailure(t, result, err, tc.wantCode, tc.message)
				if !strings.Contains(err.Error(), tc.slackCode) {
					t.Errorf("error = %q, want it to carry the Slack code %q", err, tc.slackCode)
				}
			}
			assertMethods(t, fake, tc.method)
		})
	}
}

func TestSlackConnectActions_InvalidArgumentsMakeNoCall(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{})
	tests := []struct {
		name    string
		handler actions.ActionHandler
		args    map[string]any
	}{
		{"approve without invite_id", ws.approveSlackConnectInvite, map[string]any{}},
		{"approve with blank invite_id", ws.approveSlackConnectInvite, map[string]any{inviteIDKey: " "}},
		{"decline without invite_id", ws.declineSlackConnectInvite, map[string]any{targetTeamKey: "T0456"}},
		{"remove without channel_id", ws.removeUserFromChannel, map[string]any{userIDKey: "U0456"}},
		{"remove without user_id", ws.removeUserFromChannel, map[string]any{channelIDKey: "C0123"}},
		{"remove two people", ws.removeUserFromChannel, map[string]any{channelIDKey: "C0123", userIDKey: "U0456,U0789"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, _, err := tc.handler(context.Background(), inviteArgs(t, tc.args))
			assertFailure(t, result, err, codes.InvalidArgument, "")
		})
	}
	assertMethods(t, fake)
}

// Each schema name must run its own Slack method.
func TestSlackConnectActions_SchemaRunsItsOwnMethod(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{
		methodApprove: {okResponse}, methodDecline: {okResponse}, methodList: {`{"ok": true}`}, methodKick: {okKickResponse},
	})
	registry := &recordingRegistry{}
	if err := ws.ResourceActions(context.Background(), registry); err != nil {
		t.Fatalf("ResourceActions: %v", err)
	}
	want := map[string]string{
		ActionApproveSlackConnectInvite: methodApprove,
		ActionDeclineSlackConnectInvite: methodDecline,
		ActionListSlackConnectInvites:   methodList,
		ActionRemoveUserFromChannel:     methodKick,
	}
	args := inviteArgs(t, map[string]any{inviteIDKey: "I0123", channelIDKey: "C0123", userIDKey: "U0456"})
	calls := 0
	for i, schema := range registry.schemas {
		method, ok := want[schema.GetName()]
		if !ok {
			continue
		}
		if _, _, err := registry.handlers[i](context.Background(), args); err != nil {
			t.Fatalf("%s: %v", schema.GetName(), err)
		}
		if got := fake.call(calls).method; got != method {
			t.Errorf("%s called %s, want %s", schema.GetName(), got, method)
		}
		calls++
	}
	if calls != len(want) {
		t.Errorf("ran %d actions, want %d", calls, len(want))
	}
}

func TestSlackConnectActions_NilClients(t *testing.T) {
	ws := workspaceBuilder(nil, nil, nil, false)
	args := inviteArgs(t, map[string]any{inviteIDKey: "I0123", channelIDKey: "C0123", userIDKey: "U0456"})
	for _, handler := range []actions.ActionHandler{
		ws.approveSlackConnectInvite, ws.declineSlackConnectInvite, ws.listSlackConnectInvites, ws.removeUserFromChannel,
	} {
		_, _, err := handler(context.Background(), args)
		assertCode(t, err, codes.Internal)
	}
}

// Shaped like the example in Slack's conversations.listConnectInvites
// reference. recipient_email is not in that example; it comes from the response
// types in Slack's own SDKs.
const listPageOne = `{"ok": true, "invites": [{
	"direction": "outgoing", "status": "sent", "date_last_updated": 1622591318, "invite_type": "channel",
	"invite": {"id": "I0001", "date_created": 1622591287, "date_invalid": 1623800887,
		"inviting_team": {"id": "T0001", "name": "acme"}, "inviting_user": {"id": "U0001"},
		"recipient_email": "person@example.com", "link": "https://example.com/invite"},
	"channel": {"id": "C0001", "is_private": false, "is_im": false, "name": "shared"},
	"acceptances": [{"approval_status": "pending_approval", "date_accepted": 1622591318,
		"accepting_team": {"id": "T0002", "name": "partner"}, "reviews": []}]
}], "response_metadata": {"next_cursor": "cursor-2"}}`

// No recipient, no acceptances and no response_metadata.
const listPageTwo = `{"ok": true, "invites": [{
	"direction": "incoming", "status": "sent", "invite": {"id": "I0002"}, "channel": {"id": "C0002"}
}]}`

func TestListSlackConnectInvites_MergesPages(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{methodList: {listPageOne, listPageTwo}})

	result, _, err := ws.listSlackConnectInvites(context.Background(), nil)
	assertSuccess(t, result, err, map[string]string{messageKey: "2 pending"})
	assertMethods(t, fake, methodList, methodList)
	assertFormValue(t, fake.call(0).form, "count", "500")
	assertNoFormValue(t, fake.call(0).form, "cursor")
	assertFormValue(t, fake.call(1).form, "cursor", "cursor-2")

	ids, _ := actions.GetStringSliceArg(result, inviteIDsKey)
	if !slices.Equal(ids, []string{"I0001", "I0002"}) {
		t.Errorf("invite_ids = %v", ids)
	}
	if count, _ := actions.GetIntArg(result, countKey); count != 2 {
		t.Errorf("count = %d, want 2", count)
	}

	raw, _ := actions.GetStringArg(result, invitesJSONKey)
	var parsed invitesResult
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("invites_json: %v", err)
	}
	invites := parsed.Invites
	if len(invites) != 2 || invites[0].InviteID != ids[0] || invites[1].InviteID != ids[1] {
		t.Fatalf("invites_json %s does not match invite_ids %v", raw, ids)
	}
	first := invites[0]
	if first.ChannelID != "C0001" || first.Direction != "outgoing" || first.Status != "sent" ||
		first.RecipientEmail != "person@example.com" || first.InvitingTeamID != "T0001" ||
		!slices.Equal(first.Acceptances, []inviteAcceptance{{AcceptingTeamID: "T0002", ApprovalStatus: "pending_approval"}}) {
		t.Errorf("first invite = %+v", first)
	}
}

// Slack's SDK response types also show these fields outside invite and channel.
func TestListSlackConnectInvites_FlatFields(t *testing.T) {
	ws, _ := newFakeSlackWorkspace(t, map[string][]string{methodList: {`{"ok": true, "invites": [{
		"id": "I0001", "recipient_user_id": "U0456", "inviting_team": {"id": "T0001"},
		"invite_payload": {"channel": {"id": "C0001"}}
	}]}`}})
	result, _, err := ws.listSlackConnectInvites(context.Background(), nil)
	assertSuccess(t, result, err, map[string]string{invitesJSONKey: `"invite_id":"I0001","channel_id":"C0001"`})
	raw, _ := actions.GetStringArg(result, invitesJSONKey)
	if !strings.Contains(raw, `"recipient_user_id":"U0456","inviting_team_id":"T0001"`) {
		t.Errorf("invites_json = %s", raw)
	}
}

func TestListSlackConnectInvites_Empty(t *testing.T) {
	ws, _ := newFakeSlackWorkspace(t, map[string][]string{methodList: {`{"ok": true, "invites": []}`}})
	result, _, err := ws.listSlackConnectInvites(context.Background(), nil)
	assertSuccess(t, result, err, map[string]string{invitesJSONKey: `{"invites":[]}`})
	if count, ok := actions.GetIntArg(result, countKey); !ok || count != 0 {
		t.Errorf("count = %d (present %v), want 0", count, ok)
	}
	if ids, ok := actions.GetStringSliceArg(result, inviteIDsKey); !ok || len(ids) != 0 {
		t.Errorf("invite_ids = %v (present %v), want an empty list", ids, ok)
	}
}

// A failure after the first page must not return the first page as the full list.
func TestListSlackConnectInvites_Failures(t *testing.T) {
	tests := []struct {
		name      string
		responses []string
		code      codes.Code
		message   string
	}{
		{"missing scope", []string{slackError("missing_scope")}, codes.PermissionDenied, "conversations.connect:manage"},
		{"first page rate limited", []string{rateLimitedResponse}, codes.Unavailable, "listing Slack Connect invitations failed"},
		{
			"second page stays rate limited",
			[]string{listPageOne, rateLimitedNowResponse, rateLimitedNowResponse, rateLimitedNowResponse, rateLimitedNowResponse},
			codes.Unavailable, "listing Slack Connect invitations failed",
		},
		{"second page wait too long", []string{listPageOne, rateLimitedLongResponse}, codes.Unavailable, "listing Slack Connect invitations failed"},
		{"cursor does not advance", []string{listPageOne, strings.Replace(listPageOne, "I0001", "I0003", 1)}, codes.Internal, "same page"},
		{"invite without an ID", []string{`{"ok": true, "invites": [{"direction": "outgoing"}]}`}, codes.Internal, "without an ID"},
		{"no ok and no error", []string{`{}`}, codes.Internal, "neither ok nor an error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, _ := newFakeSlackWorkspace(t, map[string][]string{methodList: tc.responses})
			result, annos, err := ws.listSlackConnectInvites(context.Background(), nil)
			assertFailure(t, result, err, tc.code, tc.message)
			if tc.code == codes.Unavailable && !client.IsRateLimited(&annos) {
				t.Error("want a rate limit annotation")
			}
		})
	}
}

func TestListSlackConnectInvites_WaitsForRateLimit(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{methodList: {
		listPageOne, rateLimitedNowResponse, `{"ok": true, "invites": [{"invite": {"id": "I0002"}}]}`,
	}})
	result, annos, err := ws.listSlackConnectInvites(context.Background(), nil)
	assertSuccess(t, result, err, nil)
	if ids, _ := actions.GetStringSliceArg(result, inviteIDsKey); !slices.Equal(ids, []string{"I0001", "I0002"}) {
		t.Errorf("invite_ids = %v", ids)
	}
	assertFormValue(t, fake.call(1).form, "cursor", "cursor-2")
	assertFormValue(t, fake.call(2).form, "cursor", "cursor-2")
	if client.IsRateLimited(&annos) {
		t.Error("a list that succeeded still reports a rate limit")
	}
}

// Short rate limits on many pages must not add up to a failure.
func TestListSlackConnectInvites_RetriesArePerPage(t *testing.T) {
	ws, fake := newFakeSlackWorkspace(t, map[string][]string{methodList: {
		listPageOne,
		rateLimitedNowResponse, rateLimitedNowResponse,
		strings.NewReplacer("I0001", "I0002", "cursor-2", "cursor-3").Replace(listPageOne),
		rateLimitedNowResponse, rateLimitedNowResponse,
		`{"ok": true, "invites": [{"invite": {"id": "I0003"}}]}`,
	}})
	result, _, err := ws.listSlackConnectInvites(context.Background(), nil)
	assertSuccess(t, result, err, nil)
	if ids, _ := actions.GetStringSliceArg(result, inviteIDsKey); !slices.Equal(ids, []string{"I0001", "I0002", "I0003"}) {
		t.Errorf("invite_ids = %v", ids)
	}
	assertFormValue(t, fake.call(6).form, "cursor", "cursor-3")
}

// Each wait here fits the limit on its own, but not together.
func TestPageWaiter_TotalWait(t *testing.T) {
	waiter := pageWaiter{waited: maxRateLimitWait - 10*time.Second}
	retry, err := waiter.wait(context.Background(), slack.SlackErrorResponse{Err: slackErrRateLimited}, nil)
	if retry || err != nil {
		t.Errorf("wait = %v, %v; want no wait once the total is used up", retry, err)
	}
}

func TestListSlackConnectInvites_StopsWaitingWhenCanceled(t *testing.T) {
	for _, response := range []string{rateLimitedResponse, slackError("ratelimited")} {
		ws, _ := newFakeSlackWorkspace(t, map[string][]string{methodList: {listPageOne, response}})
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		result, _, err := ws.listSlackConnectInvites(ctx, nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "waiting for Slack's rate limit") {
			t.Errorf("%s: error = %v, want the wait to end with the context", response, err)
		}
		if result != nil {
			t.Errorf("%s: result = %v, want nil", response, result)
		}
	}
}

func TestRemoveUserFromChannel(t *testing.T) {
	const (
		othersPageOne = `{"ok": true, "members": ["U0001"], "response_metadata": {"next_cursor": "cursor-2"}}`
		othersPageTwo = `{"ok": true, "members": ["U0002"]}`
		personPresent = `{"ok": true, "members": ["U0456"]}`
	)
	tests := []struct {
		name      string
		responses map[string][]string
		calls     []string
		code      codes.Code // codes.OK means the action succeeds.
		message   string
	}{
		{"removed", map[string][]string{methodKick: {okKickResponse}}, []string{methodKick}, codes.OK, "was removed"},
		{
			"person not in the channel",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {othersPageOne, othersPageTwo}},
			[]string{methodKick, methodMembers, methodMembers}, codes.OK, "Nothing was changed",
		},
		{
			"not_in_channel but the person is there",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {othersPageOne, personPresent}},
			[]string{methodKick, methodMembers, methodMembers}, codes.FailedPrecondition, "still a member",
		},
		{
			"members cannot be read",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {slackError("missing_scope")}},
			[]string{methodKick, methodMembers}, codes.PermissionDenied, "groups:read",
		},
		{
			"members answer has no ok",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {`{}`}},
			[]string{methodKick, methodMembers}, codes.Internal, "confirming Slack's not_in_channel answer",
		},
		{
			"members page rate limited once",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {othersPageOne, rateLimitedNowResponse, othersPageTwo}},
			[]string{methodKick, methodMembers, methodMembers, methodMembers}, codes.OK, "Nothing was changed",
		},
		{
			"members page stays rate limited",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {othersPageOne, rateLimitedLongResponse}},
			[]string{methodKick, methodMembers, methodMembers}, codes.Unavailable, "confirming Slack's not_in_channel answer",
		},
		{
			"members page repeats",
			map[string][]string{methodKick: {slackError("not_in_channel")}, methodMembers: {othersPageOne, othersPageOne}},
			[]string{methodKick, methodMembers, methodMembers}, codes.Internal, "same page",
		},
		{"no ok and no error", map[string][]string{methodKick: {`{}`}}, []string{methodKick}, codes.Internal, "removing a person"},
		{"ok with errors", map[string][]string{methodKick: {`{"ok": true, "errors": {"U0456": "failed"}}`}}, []string{methodKick}, codes.Internal, "removing a person"},
		{"channel not found", map[string][]string{methodKick: {slackError("channel_not_found")}}, []string{methodKick}, codes.NotFound, "add the Slack app to it first"},
		{"app itself", map[string][]string{methodKick: {slackError("cant_kick_self")}}, []string{methodKick}, codes.FailedPrecondition, "cannot remove itself"},
		{"general", map[string][]string{methodKick: {slackError("cant_kick_from_general")}}, []string{methodKick}, codes.FailedPrecondition, "general channel"},
		{"restricted", map[string][]string{methodKick: {slackError("restricted_action")}}, []string{methodKick}, codes.PermissionDenied, "Slack admin"},
		{"not supported", map[string][]string{methodKick: {slackError("not_supported")}}, []string{methodKick}, codes.FailedPrecondition, "another organization"},
		{"missing scope", map[string][]string{methodKick: {slackError("missing_scope")}}, []string{methodKick}, codes.PermissionDenied, "channels:manage"},
		{
			"Slack message quotes the user ID",
			map[string][]string{methodKick: {`{"ok": false, "error": "user_not_found", "response_metadata": {"messages": ["[ERROR] no user U0456"]}}`}},
			[]string{methodKick}, codes.NotFound, "could not find that user ID",
		},
		{"rate limited", map[string][]string{methodKick: {rateLimitedResponse}}, []string{methodKick}, codes.Unavailable, "removing a person"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, fake := newFakeSlackWorkspace(t, tc.responses)
			result, _, err := ws.removeUserFromChannel(context.Background(), inviteArgs(t, map[string]any{
				channelIDKey: " C0123 ", userIDKey: " U0456 ",
			}))
			if tc.code == codes.OK {
				assertSuccess(t, result, err, map[string]string{channelIDKey: "C0123", userIDKey: "U0456", messageKey: tc.message})
			} else {
				assertFailure(t, result, err, tc.code, tc.message)
				if strings.Contains(err.Error(), "U0456") {
					t.Errorf("error %q contains the user ID", err)
				}
			}
			assertMethods(t, fake, tc.calls...)
			form := fake.call(0).form
			assertFormValue(t, form, "channel", "C0123")
			assertFormValue(t, form, "user", "U0456")
			if got := fake.call(0).auth; got != "Bearer test-token" {
				t.Errorf("Authorization = %q, want the bot token", got)
			}
			for i := 1; i < len(tc.calls); i++ {
				assertFormValue(t, fake.call(i).form, "channel", "C0123")
				if i >= 2 {
					assertFormValue(t, fake.call(i).form, "cursor", "cursor-2")
				}
			}
		})
	}
}

// The new actions must work on a plan with no Business+ token, and must use the
// base URL override.
func TestNewSlack_SlackConnectWithoutBusinessPlus(t *testing.T) {
	fake := &fakeSlack{t: t, responses: map[string][]string{"api/" + methodApprove: {okResponse}}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	s, err := NewSlack(context.Background(), "bot-token", "", false, server.URL+"/api/")
	if err != nil {
		t.Fatalf("NewSlack: %v", err)
	}
	for _, syncer := range s.ResourceSyncers(context.Background()) {
		ws, ok := syncer.(*workspaceResourceType)
		if !ok {
			continue
		}
		result, _, err := ws.approveSlackConnectInvite(context.Background(), inviteArgs(t, map[string]any{inviteIDKey: "I0123"}))
		assertSuccess(t, result, err, nil)
	}
	assertMethods(t, fake, "api/"+methodApprove)
	if got := fake.call(0).auth; got != "Bearer bot-token" {
		t.Errorf("Authorization = %q, want the bot token", got)
	}
}
