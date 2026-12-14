package rbac

import (
	"testing"

	"forgeci/internal/db"
)

func TestHierarchy(t *testing.T) {
	if !AtLeast(db.RoleAdmin, db.RoleViewer) {
		t.Error("admin should be >= viewer")
	}
	if !AtLeast(db.RoleMaintainer, db.RoleDeveloper) {
		t.Error("maintainer should be >= developer")
	}
	if AtLeast(db.RoleDeveloper, db.RoleMaintainer) {
		t.Error("developer should not be >= maintainer")
	}
	if AtLeast("bogus", db.RoleViewer) {
		t.Error("unknown role must not pass")
	}
	if AtLeast(db.RoleViewer, "bogus") {
		t.Error("unknown target role must not pass")
	}
}

func TestPermissions(t *testing.T) {
	cases := []struct {
		role string
		perm Permission
		want bool
	}{
		{db.RoleViewer, PermView, true},
		{db.RoleViewer, PermTrigger, false},
		{db.RoleViewer, PermRecipeWrite, false},
		{db.RoleDeveloper, PermTrigger, true},
		{db.RoleDeveloper, PermRecipeWrite, true},
		{db.RoleDeveloper, PermPipelineWrite, false},
		{db.RoleMaintainer, PermPipelineWrite, true},
		{db.RoleMaintainer, PermRunnerManage, true},
		{db.RoleMaintainer, PermUserManage, false},
		{db.RoleAdmin, PermUserManage, true},
		{db.RoleAdmin, PermSettingsManage, true},
		{db.RoleAdmin, "nonsense", false},
	}
	for _, c := range cases {
		if got := Allow(c.role, c.perm); got != c.want {
			t.Errorf("Allow(%s, %s) = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
}

func TestValidRole(t *testing.T) {
	for _, r := range []string{db.RoleViewer, db.RoleDeveloper, db.RoleMaintainer, db.RoleAdmin} {
		if !ValidRole(r) {
			t.Errorf("%s should be valid", r)
		}
	}
	if ValidRole("superuser") {
		t.Error("superuser should be invalid")
	}
}
