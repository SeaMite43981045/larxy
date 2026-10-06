package store

// migration0003RBAC adds roles, their permissions and their instance scope.
//
// The admin role is stored with all_permissions = 1 rather than as a list of
// permission rows. The permission list grows (M3 and M4 add capabilities), and a
// stored list would have to be topped up every time — miss it once and you have
// an administrator who is mysteriously missing one ability. operator and viewer
// do keep explicit lists, because a newly added permission must not be handed to
// them silently.
var migration0003RBAC = migration{
	name: "0003_roles_and_permissions",
	stmts: []string{
		`CREATE TABLE roles (
			name            TEXT PRIMARY KEY,
			builtin         INTEGER NOT NULL DEFAULT 0,
			all_permissions INTEGER NOT NULL DEFAULT 0,
			all_instances   INTEGER NOT NULL DEFAULT 1,
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		)`,

		`CREATE TABLE role_permissions (
			role_name  TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
			permission TEXT NOT NULL,
			PRIMARY KEY (role_name, permission)
		)`,

		// A grant is meaningless once the instance is gone, so it goes with it.
		// If an instance of the same name is later created, the grant applies
		// again, which is the behaviour an operator would expect.
		`CREATE TABLE role_instances (
			role_name     TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
			instance_name TEXT NOT NULL REFERENCES instances(name) ON DELETE CASCADE,
			PRIMARY KEY (role_name, instance_name)
		)`,

		// SQLite cannot add a column that has both a non-NULL default and a
		// foreign key through ALTER TABLE, so the reference to roles is enforced
		// in the store instead. The default keeps existing rows valid: whoever
		// exists before RBAC is the administrator.
		`ALTER TABLE users ADD COLUMN role_name TEXT NOT NULL DEFAULT 'admin'`,
		`ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0`,
	},
}
