// Package slackapi is the Slack Web API and SCIM client shared by baton-slack
// and baton-slack-enterprise.
//
// A Client holds two tokens and each method picks one:
//
//   - the bot token (xoxb) for workspace-scoped reads: users.list, users.info,
//     usergroups.*.list and auth.teams.list;
//   - the user token (xoxp, an admin's) for SCIM, admin.* and
//     usergroups.users.update.
//
// Every method that calls Slack returns the rate-limit data uhttp read from the response. Slack
// reports most API failures as HTTP 200 with {"ok":false,"error":"..."}; the
// client turns those into gRPC status errors through MapSlackErrorToGRPCCode,
// and WrapError does the same for errors from the slack-go library.
package slackapi
