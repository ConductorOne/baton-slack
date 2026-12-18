package slackapi

// Workspace role IDs as Slack names them on users and in admin.users.set*.
const (
	PrimaryOwnerRoleID       = "primary_owner"
	OwnerRoleID              = "owner"
	AdminRoleID              = "admin"
	MultiChannelGuestRoleID  = "multi_channel_guest"
	SingleChannelGuestRoleID = "single_channel_guest"
	InvitedMemberRoleID      = "invited_member"
	BotRoleID                = "bot"
	MemberRoleID             = "member"
	// RegularRoleID is the empty role: a regular member, same as MemberRoleID.
	RegularRoleID = ""
)
