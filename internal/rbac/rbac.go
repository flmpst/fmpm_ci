// Package rbac implements the ForgeCI role hierarchy and permission checks.
//
// Roles, from least to most privileged: viewer < developer < maintainer < admin.
package rbac

import "forgeci/internal/db"

// Permission is a capability checked by API handlers.
type Permission string

const (
	PermView           Permission = "view"            // read jobs, recipes, logs, artifacts
	PermTrigger        Permission = "trigger"         // create jobs / run pipelines
	PermCancel         Permission = "cancel"          // cancel jobs
	PermRecipeWrite    Permission = "recipe:write"    // create/update/delete recipes & attachments
	PermPipelineWrite  Permission = "pipeline:write"  // manage pipelines
	PermRunnerManage   Permission = "runner:manage"   // pair/revoke/rotate runners
	PermUserManage     Permission = "user:manage"     // manage users & roles
	PermSettingsManage Permission = "settings:manage" // server settings, builtin login toggle
	PermStorageManage  Permission = "storage:manage"  // artifact storage + retention
)

var roleRank = map[string]int{
	db.RoleViewer:     1,
	db.RoleDeveloper:  2,
	db.RoleMaintainer: 3,
	db.RoleAdmin:      4,
}

var minimumRole = map[Permission]string{
	PermView:           db.RoleViewer,
	PermTrigger:        db.RoleDeveloper,
	PermCancel:         db.RoleDeveloper,
	PermRecipeWrite:    db.RoleDeveloper,
	PermPipelineWrite:  db.RoleMaintainer,
	PermRunnerManage:   db.RoleMaintainer,
	PermUserManage:     db.RoleAdmin,
	PermSettingsManage: db.RoleAdmin,
	PermStorageManage:  db.RoleAdmin,
}

// ValidRole reports whether role is a known role name.
func ValidRole(role string) bool {
	_, ok := roleRank[role]
	return ok
}

// AtLeast reports whether have is at least as privileged as want.
func AtLeast(have, want string) bool {
	hr, ok := roleRank[have]
	wr, ok2 := roleRank[want]
	return ok && ok2 && hr >= wr
}

// Allow reports whether role grants perm.
func Allow(role string, perm Permission) bool {
	min, ok := minimumRole[perm]
	if !ok {
		return false
	}
	return AtLeast(role, min)
}

// CanManageUser reports whether actor may modify target. Admins may modify
// anyone; nobody else may modify users at all.
func CanManageUser(actorRole string) bool {
	return Allow(actorRole, PermUserManage)
}
