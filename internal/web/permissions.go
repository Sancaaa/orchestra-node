package web

import "orchestra-node/internal/store"

// Action names a capability required by a route. can() is the single place that
// maps roles to actions; the UI only hides buttons for politeness.
type Action string

const (
	ActionSelf        Action = "self"
	ActionView        Action = "view"
	ActionOperate     Action = "operate"
	ActionClusterRoot Action = "cluster.admin"
	ActionManageUsers Action = "users.manage"
	ActionSettings    Action = "settings.manage"
)

// roleRank orders global roles: higher roles include every lower capability.
var roleRank = map[string]int{
	store.RoleViewer:   1,
	store.RoleOperator: 2,
	store.RoleAdmin:    3,
}

// minRole is the minimum role allowed to perform each Action.
var minRole = map[Action]string{
	ActionSelf:        store.RoleViewer,
	ActionView:        store.RoleViewer,
	ActionOperate:     store.RoleOperator,
	ActionClusterRoot: store.RoleAdmin,
	ActionManageUsers: store.RoleAdmin,
	ActionSettings:    store.RoleAdmin,
}

// can reports whether u may perform a. Unknown actions, unknown roles, and
// disabled accounts are always refused.
func can(u store.User, a Action) bool {
	need, ok := minRole[a]
	if !ok || u.Disabled {
		return false
	}
	have := roleRank[u.Role]
	return have > 0 && have >= roleRank[need]
}
