package slackapi

const (
	baseScimUrl    = "https://api.slack.com"
	baseGovScimUrl = "https://api.slack-gov.com"
	baseUrl        = "https://slack.com"
	baseGovUrl     = "https://slack-gov.com"
)

// Web API methods. Reference: https://docs.slack.dev/reference/methods
const (
	// https://docs.slack.dev/reference/methods/users.info (scope: users:read)
	UrlPathGetUserInfo = "/api/users.info"
	// https://docs.slack.dev/reference/methods/users.list (scope: users:read)
	UrlPathGetUsers = "/api/users.list"
	// https://docs.slack.dev/reference/methods/usergroups.list (scope: usergroups:read)
	UrlPathGetUserGroups = "/api/usergroups.list"
	// https://docs.slack.dev/reference/methods/usergroups.users.list (scope: usergroups:read)
	UrlPathGetUserGroupMembers = "/api/usergroups.users.list"
	// https://docs.slack.dev/reference/methods/usergroups.users.update (scope: usergroups:write)
	UrlPathUpdateUserGroupMembers = "/api/usergroups.users.update"
	// https://docs.slack.dev/reference/methods/auth.teams.list (scope: none)
	UrlPathAuthTeamsList = "/api/auth.teams.list"
)

// Enterprise Grid admin methods.
const (
	// https://docs.slack.dev/reference/methods/admin.users.list (scope: admin.users:read)
	UrlPathGetUsersAdmin = "/api/admin.users.list"
	// https://docs.slack.dev/reference/methods/admin.teams.list (scope: admin.teams:read)
	UrlPathGetTeams = "/api/admin.teams.list"
	// https://docs.slack.dev/reference/methods/admin.roles.listAssignments (scope: admin.roles:read)
	UrlPathGetRoleAssignments = "/api/admin.roles.listAssignments"
	// https://docs.slack.dev/reference/methods/admin.users.setRegular (scope: admin.users:write)
	UrlPathSetRegular = "/api/admin.users.setRegular"
	// https://docs.slack.dev/reference/methods/admin.users.setAdmin (scope: admin.users:write)
	UrlPathSetAdmin = "/api/admin.users.setAdmin"
	// https://docs.slack.dev/reference/methods/admin.users.setOwner (scope: admin.users:write)
	UrlPathSetOwner = "/api/admin.users.setOwner"
	// https://docs.slack.dev/reference/methods/admin.users.remove (scope: admin.users:write)
	UrlPathUserRemove = "/api/admin.users.remove"
	// https://docs.slack.dev/reference/methods/admin.users.assign (scope: admin.users:write)
	UrlPathUserAdd = "/api/admin.users.assign"
	// https://docs.slack.dev/reference/methods/admin.users.invite (scope: admin.users:write)
	UrlPathUserInvite = "/api/admin.users.invite"
	// https://docs.slack.dev/reference/methods/admin.roles.addAssignments (scope: admin.roles:write)
	UrlPathAssignEnterpriseRole = "/api/admin.roles.addAssignments"
	// https://docs.slack.dev/reference/methods/admin.roles.removeAssignments (scope: admin.roles:write)
	UrlPathUnassignEnterpriseRole = "/api/admin.roles.removeAssignments"
)

// SCIM paths take the SCIM version, then the resource ID. Every SCIM endpoint
// needs a user token with the admin scope. Reference: https://docs.slack.dev/reference/scim-api
const (
	UrlPathIDPGroup  = "/scim/%s/Groups/%s"
	UrlPathIDPGroups = "/scim/%s/Groups"
	UrlPathIDPUser   = "/scim/%s/Users/%s"
	UrlPathIDPUsers  = "/scim/%s/Users"
)
