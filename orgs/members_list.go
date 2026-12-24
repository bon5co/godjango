package orgs

import (
	"net/http"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
)

const membersTitle = "Members"

// membersJoinedLayout is how a member's joined date is shown (S18).
const membersJoinedLayout = "2006-01-02"

// membersList answers GET /o/{slug}/members/ (S18).
func (handlers *Handlers) membersList(response http.ResponseWriter, request *http.Request) {
	handlers.membersRender(response, request, http.StatusOK, "")
}

// membersRender renders the Members page. A rule violation re-renders it with
// status 422 and the violated rule's message in an alert block. The page is
// built from a fresh read of the member list, so what it shows (and which
// controls it offers) is what is true now, whatever the request context held
// when the middleware ran.
func (handlers *Handlers) membersRender(response http.ResponseWriter, request *http.Request, status int, message string) {
	current, ok := Current(request)
	user, userOK := web.CurrentUser(request)
	if !ok || !userOK {
		respondNotFound(response, request)
		return
	}
	organization := current.Organization
	members, err := handlers.store.Members(request.Context(), organization.ID)
	if err != nil {
		respondUnavailable(response, request, "member list failed", err)
		return
	}

	// Which owners are active decides what the last-owner rule still allows.
	active, err := activeOwners(request.Context(), handlers.store.db, organization.ID)
	if err != nil {
		respondUnavailable(response, request, "owner lookup failed", err)
		return
	}
	var self *Member
	for index := range members {
		if members[index].UserID == user.ID {
			self = &members[index]
		}
	}
	if self == nil {
		// The viewer was removed since the middleware looked: the same 404 a
		// non-member gets.
		respondNotFound(response, request)
		return
	}
	selfRule := membersRuleOf(organization, *self)

	base := "/o/" + organization.Slug + "/"
	token := web.CSRFToken(request)
	rows := make([]view.MemberRow, 0, len(members))
	for _, member := range members {
		target := membersRuleOf(organization, member)
		owners := ownersFor(active, member.UserID, member.Role)
		var actions []templ.Component
		if options := membersRoleOptions(self.Role, target, owners); len(options) > 0 {
			actions = append(actions, view.MemberRoleForm(view.MemberRoleFormData{
				Action:      base + "members/" + member.UserID + "/role/",
				CSRFToken:   token,
				Field:       "role",
				Label:       "Role of " + member.Username,
				Options:     options,
				SubmitLabel: "Change role",
			}))
		}
		if CanRemove(self.Role, member.UserID == self.UserID, target, owners) == nil {
			actions = append(actions, view.ActionForm(view.ActionFormData{
				Action:    base + "members/" + member.UserID + "/remove/",
				CSRFToken: token,
				Label:     "Remove",
			}))
		}
		rows = append(rows, view.MemberRow{
			TestID:   "member-" + member.Username,
			Username: member.Username,
			Email:    member.Email,
			Role:     string(member.Role),
			Joined:   member.JoinedAt.UTC().Format(membersJoinedLayout),
			Actions:  actions,
		})
	}

	var components []templ.Component
	if message != "" {
		components = append(components, view.FlashMessages([]view.Flash{{Level: view.FlashError, Message: message}}))
	}
	components = append(components, view.MemberTable(view.MemberTableData{Rows: rows}))
	if CanLeave(selfRule, ownersFor(active, self.UserID, self.Role)) == nil {
		components = append(components, view.ActionForm(view.ActionFormData{
			Action:    base + "leave/",
			CSRFToken: token,
			Label:     "Leave",
		}))
	}
	links := []templ.Component{view.Link(base, "Back to "+organization.Name)}
	if Allowed(self.Role, InviteMember, RolePermissions{}) {
		links = append(links, view.Link(base+"invitations/", "Invitations"))
	}
	components = append(components, view.List(links...))
	renderOrgPage(response, request, membersTitle, status, components...)
}

// membersRuleOf is a listed member as the role rules see them.
func membersRuleOf(organization Organization, member Member) RuleMember {
	return membersRuleMember(organization, Membership{UserID: member.UserID, Role: member.Role})
}

// membersRoleOptions lists the roles the viewer may set on target, in role
// order, the current one marked selected. It is empty when no role other than
// the current one may be set, so the select is not offered where it could only
// be refused. The list comes from the same rule helper the server applies.
func membersRoleOptions(actor Role, target RuleMember, owners int) []view.MemberRoleOption {
	var options []view.MemberRoleOption
	changes := 0
	for _, role := range Roles() {
		if CanChangeRole(actor, target, role, owners) != nil {
			continue
		}
		if role != target.Role {
			changes++
		}
		options = append(options, view.MemberRoleOption{
			Value:    string(role),
			Label:    string(role),
			Selected: role == target.Role,
		})
	}
	if changes == 0 {
		return nil
	}
	return options
}
