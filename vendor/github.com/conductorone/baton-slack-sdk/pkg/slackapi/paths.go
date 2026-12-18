package slackapi

const (
	baseScimUrl    = "https://api.slack.com"
	baseGovScimUrl = "https://api.slack-gov.com"
	baseUrl        = "https://slack.com"
	baseGovUrl     = "https://slack-gov.com"
)

// Web API methods. Reference: https://docs.slack.dev/reference/methods
const (
	// https://docs.slack.dev/reference/methods/users.info
	UrlPathGetUserInfo = "/api/users.info"
	// https://docs.slack.dev/reference/methods/users.list
	UrlPathGetUsers = "/api/users.list"
	// https://docs.slack.dev/reference/methods/usergroups.list
	UrlPathGetUserGroups = "/api/usergroups.list"
	// https://docs.slack.dev/reference/methods/usergroups.users.list
	UrlPathGetUserGroupMembers = "/api/usergroups.users.list"
	// https://docs.slack.dev/reference/methods/usergroups.users.update
	UrlPathUpdateUserGroupMembers = "/api/usergroups.users.update"
	// https://docs.slack.dev/reference/methods/auth.teams.list
	UrlPathAuthTeamsList = "/api/auth.teams.list"
)

// Enterprise Grid admin methods.
const (
	// https://docs.slack.dev/reference/methods/admin.users.list
	UrlPathGetUsersAdmin = "/api/admin.users.list"
	// https://docs.slack.dev/reference/methods/admin.teams.list
	UrlPathGetTeams = "/api/admin.teams.list"
	// https://docs.slack.dev/reference/methods/admin.roles.listAssignments
	UrlPathGetRoleAssignments = "/api/admin.roles.listAssignments"
	// https://docs.slack.dev/reference/methods/admin.users.setRegular
	UrlPathSetRegular = "/api/admin.users.setRegular"
	// https://docs.slack.dev/reference/methods/admin.users.setAdmin
	UrlPathSetAdmin = "/api/admin.users.setAdmin"
	// https://docs.slack.dev/reference/methods/admin.users.setOwner
	UrlPathSetOwner = "/api/admin.users.setOwner"
	// https://docs.slack.dev/reference/methods/admin.users.remove
	UrlPathUserRemove = "/api/admin.users.remove"
	// https://docs.slack.dev/reference/methods/admin.users.assign
	UrlPathUserAdd = "/api/admin.users.assign"
	// https://docs.slack.dev/reference/methods/admin.users.invite
	UrlPathUserInvite = "/api/admin.users.invite"
	// https://docs.slack.dev/reference/methods/admin.roles.addAssignments
	UrlPathAssignEnterpriseRole = "/api/admin.roles.addAssignments"
	// https://docs.slack.dev/reference/methods/admin.roles.removeAssignments
	UrlPathUnassignEnterpriseRole = "/api/admin.roles.removeAssignments"
)

// SCIM paths take the SCIM version, then the resource ID. Every SCIM endpoint
// needs an admin user token. Reference: https://docs.slack.dev/reference/scim-api
const (
	UrlPathIDPGroup  = "/scim/%s/Groups/%s"
	UrlPathIDPGroups = "/scim/%s/Groups"
	UrlPathIDPUser   = "/scim/%s/Users/%s"
	UrlPathIDPUsers  = "/scim/%s/Users"
)
