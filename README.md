`baton-slack` is a connector for Slack built using the [Baton SDK](https://github.com/conductorone/baton-sdk). It communicates with the Slack API to sync data about workspaces, workspace roles, users, user groups, and IDP groups.

Check out [Baton](https://github.com/conductorone/baton-sdk) to learn more the project in general.

> **Note**: For grant and revoke operations on roles, and account creation/management features, please use [`baton-slack-enterprise`](https://github.com/conductorone/baton-slack-enterprise) instead. This connector syncs Slack resources, provisions IDP group membership on Business+, and provides the actions described below.

# Getting Started

## Prerequisites

1. Create a Slack app. You can follow [this Slack quickstart guide](https://api.slack.com/authentication/basics).
2. Set needed Bot Token Scopes for the app: 
  - channels:join
  - channels:read
  - groups:read
  - team:read
  - usergroups:read
  - users.profile:read
  - users:read
  - users:read.email
  - conversations.connect:write (optional: only for the `invite_external_user_to_channel` action, which sends Slack Connect invitations; needs a paid Slack plan)
  - conversations.connect:manage (optional: only for the actions that approve, decline and list Slack Connect invitations; approve and decline need a paid Slack plan, and a workspace owner or admin must install the app)
  - channels:manage and groups:write (optional: only for the `remove_user_from_channel` action, for public and private channels)
3. Install the app to your workspace.
4. Use Bot User OAuth Token as token in `baton-slack`.

For the Business+ plan the same rules apply for creating an app. There is
a difference in setting scopes, for applications that will be installed on
organization level, User Token Scopes should be set as well as bot scopes. The User
Token is used for the SCIM API, which syncs users and IDP groups, provisions IDP group
membership, and enables or disables users. It needs one scope:
  - admin

Do not add the other `admin.*` scopes. Slack grants them only on Enterprise Grid.

5. **Permissions for User Activation/Deactivation Actions**: To use the enable_user and disable_user actions, you need:
  - A Business+ token with admin permissions in order to access the SCIM API
  - See [Slack SCIM API Permissions](https://docs.slack.dev/admins/scim-api/#permissions) for more details 

6. **Permissions for the Slack Connect invite action**: `invite_external_user_to_channel` is registered on the `workspace` resource type and calls [`conversations.inviteShared`](https://docs.slack.dev/reference/methods/conversations.inviteShared) with the bot token. You need:
  - The optional `conversations.connect:write` bot token scope, and a paid Slack plan
  - The workspace setting "Slack Connect Channels" (in the Slack admin pages, under Settings > Permissions) must allow the invitation (only limited invitations allowed means `external_limited` must stay `true`)
  - The app to be a member of the channel. The action joins a public channel by itself; a channel member must add the app to a private channel
  - Arguments: `channel_id`, exactly one of `email` or `user_id`, and optionally `external_limited` (default `true`). One person per call. A person invited by `email` must accept the invitation; a person invited by `user_id` can get access immediately. Inviting an existing member by `email` sends another invitation. Prefer `email`: Slack accepts `user_id` only for someone your app already shares a channel with

7. **Other Slack Connect actions**, also on the `workspace` resource type:
  - `approve_slack_connect_invite` and `decline_slack_connect_invite` take `invite_id` and an optional `target_team`. Approval works only after the invited person accepts
  - `list_slack_connect_invites` takes no arguments. Slack allows about one call per minute
  - `remove_user_from_channel` takes `channel_id` and `user_id`, and the app must be in the channel. Slack does not document whether it works for people from another organization
  - No action cancels a sent invitation that nobody has accepted. Revoke it in Slack, or let it expire

To work with Business+ APIs use User OAuth Token passed as
`--business-plus-token` along with the Bot User OAuth Token passed via `--token` flag.
To work with GovSlack instances use `--gov-env` flag along with the `--business-plus-token`.

## brew

```
brew install conductorone/baton/baton conductorone/baton/baton-slack
baton-slack
baton resources
```

## docker

```
docker run --rm -v $(pwd):/out -e BATON_TOKEN=token public.ecr.aws/conductorone/baton-slack:latest -f "/out/sync.c1z"
```

## source

```
git clone --depth 1 https://github.com/ConductorOne/baton-sdk && (cd baton-sdk && go install ./cmd/baton)
go install github.com/conductorone/baton-slack/cmd/baton-slack@main

BATON_TOKEN=token
baton resources
```

# Data Model

`baton-slack` pulls down information about the following Slack resources:
- Workspaces
- Users
- User Groups
- Workspace roles

With SSO configured (Business+ plan):
- IDP groups

If you have SSO configured for your Business+ organization you can also
sync IDP groups and provision them. Pass the User OAuth Token with `--business-plus-token`,
and add `--provisioning` to grant and revoke membership.

# Contributing, Support, and Issues

We started Baton because we were tired of taking screenshots and manually 
building spreadsheets. We welcome contributions, and ideas, no matter how 
small&mdash;our goal is to make identity and permissions sprawl less painful for 
everyone. If you have questions, problems, or ideas: Please open a GitHub Issue!

See [CONTRIBUTING.md](https://github.com/ConductorOne/baton/blob/main/CONTRIBUTING.md) for more details.

# `baton-slack` Command Line Usage

```
baton-slack

Usage:
  baton-slack [flags]
  baton-slack [command]

Available Commands:
  capabilities       Get connector capabilities
  completion         Generate the autocompletion script for the specified shell
  help               Help about any command

Flags:
      --business-plus-token string The Slack user oauth token used to connect to the Slack Business+ Admin API ($BATON_BUSINESS_PLUS_TOKEN)
      --client-id string           The client ID used to authenticate with ConductorOne ($BATON_CLIENT_ID)
      --client-secret string       The client secret used to authenticate with ConductorOne ($BATON_CLIENT_SECRET)
  -f, --file string               The path to the c1z file to sync with ($BATON_FILE) (default "sync.c1z")
  -h, --help                      help for baton-slack
      --log-format string         The output format for logs: json, console ($BATON_LOG_FORMAT) (default "json")
      --log-level string          The log level: debug, info, warn, error ($BATON_LOG_LEVEL) (default "info")
  -p, --provisioning              This must be set in order for provisioning actions to be enabled ($BATON_PROVISIONING)
      --skip-full-sync            This must be set to skip a full sync ($BATON_SKIP_FULL_SYNC)
      --gov-env                   Flag indicating that is a GovSlack instance. ($BATON_GOV_ENV)
      --ticketing                 This must be set to enable ticketing support ($BATON_TICKETING)
      --token string              required: The Slack bot user oauth token used to connect to the Slack API ($BATON_TOKEN)
  -v, --version                   version for baton-slack

Use "baton-slack [command] --help" for more information about a command.
```
