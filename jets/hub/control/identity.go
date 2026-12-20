package control

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The hub control user and its role: the identity a run a hub requested starts
// as, on a spoke. They are not seeded by jets_init_db.sql, which every stack
// applies at every deployment: a stack that never polls for requests has
// neither. EnsureServiceIdentity creates them when the poll starts.
//
// The user cannot sign in. Its password is not a bcrypt hash, so every password
// is refused (Server.Login, user.VerifyPassword), and its login is not an
// email, so nobody can register it (user.Validate). It is created active,
// because a step checks its actor's capabilities and an inactive user holds
// none; deactivating it on the user admin screen stops every hub-requested run
// at its next step, and a later start leaves it deactivated. Its roles are the
// installation's once it exists.
//
// The role holds runbook_execute and jetstore_read: what a query, a wait, an
// assert, a pause, a manual step and a repeat need. A ddl, and a pipeline step
// or a compile that asks for confirmation, wait for a person and run as the
// person who accepts them; a ddl with a preview waits with its preview owed,
// which runs as the person who asks for it (datatable.RunbookExecutor.Preview),
// so the role needs no workspace_ide. A start_pending step, and a pipeline step
// or a compile that does not ask, are refused for want of run_pipelines or
// workspace_ide, and the run pauses for a person to retry it.
// A start adds back a capability of the two that is missing, and removes none
// the installation added. jets_init_db.sql's withdrawn CTE only touches the
// roles it seeds, so a deployment leaves this role's rows as they are.
const (
	serviceRole        = "hub_control"
	serviceRoleDetails = "The hub control user's role: the runbook runs a hub requests start as it"
	servicePassword    = "invalid"
)

// serviceCapabilities are the role's capabilities, named as jets_init_db.sql
// names every capability.
var serviceCapabilities = []string{"runbook_execute", "jetstore_read"}

// EnsureServiceIdentity creates the role, its capabilities and the user, in one
// transaction, each only when it is missing.
func EnsureServiceIdentity(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("no database pool")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `INSERT INTO jetsapi.roles (role, details) VALUES ($1, $2)
		ON CONFLICT (role) DO NOTHING`, serviceRole, serviceRoleDetails); err != nil {
		return fmt.Errorf("the %s role: %v", serviceRole, err)
	}
	for _, c := range serviceCapabilities {
		if _, err = tx.Exec(ctx, `INSERT INTO jetsapi.role_capability (role, capability) VALUES ($1, $2)
			ON CONFLICT ON CONSTRAINT role_capability_unique_cstraint DO NOTHING`, serviceRole, c); err != nil {
			return fmt.Errorf("the %s role's %s: %v", serviceRole, c, err)
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO jetsapi.users (user_email, name, password, encrypted_roles, is_active)
		VALUES ($1, 'hub control', $2, ARRAY[$3::text], 1) ON CONFLICT DO NOTHING`,
		ServiceUser, servicePassword, serviceRole); err != nil {
		return fmt.Errorf("the %s user: %v", ServiceUser, err)
	}
	return tx.Commit(ctx)
}
