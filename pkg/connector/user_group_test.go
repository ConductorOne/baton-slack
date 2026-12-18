package connector

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/types/resource"
	"github.com/slack-go/slack"
)

// usergroups.users.list needs team_id with an org-level token (Slack ignores it
// for a workspace token), so Grants must send the group's workspace.
func TestUserGroupGrants_SendsWorkspaceTeamID(t *testing.T) {
	cases := []struct {
		name       string
		parent     *v2.ResourceId
		wantTeamID string
	}{
		{"group in a workspace", &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: "T123"}, "T123"},
		{"group without a parent", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var form url.Values
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				form, _ = url.ParseQuery(string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"ok":true,"users":["U1","U2"]}`)
			}))
			t.Cleanup(server.Close)

			builder := userGroupBuilder(slack.New("test-token", slack.OptionAPIURL(server.URL+"/")), nil)
			group := &v2.Resource{
				Id:               &v2.ResourceId{ResourceType: resourceTypeUserGroup.Id, Resource: "S1"},
				ParentResourceId: tc.parent,
			}

			grants, _, err := builder.Grants(context.Background(), group, resource.SyncOpAttrs{})
			if err != nil {
				t.Fatalf("Grants: %v", err)
			}
			if len(grants) != 2 {
				t.Fatalf("got %d grants, want 2", len(grants))
			}
			if got := form.Get("usergroup"); got != "S1" {
				t.Errorf("usergroup = %q, want S1", got)
			}
			if got := form.Get("team_id"); got != tc.wantTeamID {
				t.Errorf("team_id = %q, want %q", got, tc.wantTeamID)
			}
			if _, sent := form["team_id"]; tc.wantTeamID == "" && sent {
				t.Error("team_id sent for a group without a workspace")
			}
		})
	}
}
