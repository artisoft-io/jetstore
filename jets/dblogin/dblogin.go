// Package dblogin sets up the two restricted database logins that SQL sent by
// a user runs on, and opens connections as them.
//
// # Why logins, and not SET ROLE
//
// A user's SQL used to run on the apiserver's own connection, either as the
// apiserver's database user or after SET LOCAL ROLE to a restricted role. A
// session may switch back to any role its *session user* (the login) is a
// member of, and the statement itself can do it: set_config('role', ...) in a
// DO block or a function call. So a role switch on the apiserver's login
// restricts nothing that the SQL being restricted cannot undo. The restriction
// holds only when the session user itself is the restricted role, which is what
// these logins are. Their session user is a member of nothing but its group
// role, so there is nothing to switch back to.
//
// # The roles
//
//   - Reader, jets_reader: every read a user sends SQL on (raw_query,
//     raw_query_map, the data-table read and its SQL fragments, a runbook's
//     query and wait steps). It reads every table in the schemas the
//     apiserver's user owns, and public, except the secret columns and the
//     login table, and calls no extension's functions.
//   - IDE, jets_ide: the free-SQL paths that write (the Query Tool, Submit DDL,
//     a runbook's ddl steps), the workspace's own init scripts (update_db) and
//     its reports (run_reports).
//     It reads and writes every table those schemas hold, and creates tables
//     outside jetsapi, except that it only reads the security tables (users,
//     roles, role_capability, secret_rotation), without their secret columns.
//     It holds no TRIGGER privilege: a trigger it put on a table the apiserver
//     writes would run as the apiserver. On its own tables the code guard
//     (codeguard.go) refuses the code that would run as their reader.
//
// Each group role is NOLOGIN and holds the grants. The login that connects is
// a per-database member of it (LoginName), because roles are cluster-wide and
// each database keeps its own password: two databases on one cluster would
// otherwise reset each other's. The apiserver's user is a member of both
// logins, so it may cancel their statements (a runbook's Abort) and owns, by
// membership, the tables the IDE login creates.
//
// # The password
//
// Generated once per database, kept in jetsapi.restricted_login, which only the
// apiserver's user may read, and sent to PostgreSQL as a SCRAM verifier, so the
// password itself is never in a statement a server log could record. No
// deployment setting is involved, and every apiserver task and update_db read
// the same one.
package dblogin

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// Reader is the group role a user's reads run as.
	Reader = "jets_reader"
	// IDE is the group role the free-SQL paths, the workspace scripts and the
	// workspace's reports run as.
	IDE = "jets_ide"

	// LoginTable holds each login's password. Neither login may read it.
	LoginTable = "jetsapi.restricted_login"

	// ensureLock serialises Ensure across apiservers and update_db starting
	// together on one database. An advisory lock is scoped to its database
	// and roles are cluster-wide, so it does not serialise two databases of
	// one cluster: ensureRole and grantRole tolerate the other's statements.
	ensureLock = 7_095_000_001
)

// SecretColumns are the columns neither login may read, by table. Every other
// column of these tables stays readable, so the screens that list users work.
var SecretColumns = map[string][]string{
	"jetsapi.users":           {"password", "git_token"},
	"jetsapi.secret_rotation": {"secret"},
}

// SecurityTables are the tables the IDE login may only read: who the users
// are, what each role may do, and the secrets. They change through
// jets_init_db.sql and the Users screen, both on the apiserver's own user.
var SecurityTables = []string{
	"jetsapi.users",
	"jetsapi.roles",
	"jetsapi.role_capability",
	"jetsapi.secret_rotation",
}

// ideExtensions are the extensions whose functions the IDE login may call:
// Aurora's export to S3, which Submit DDL is used for.
var ideExtensions = []string{"aws_s3", "aws_commons"}

// LoginName is the login role of group in the current database of q.
func LoginName(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, group string) (string, error) {
	var db string
	if err := q.QueryRow(ctx, "SELECT current_database()").Scan(&db); err != nil {
		return "", fmt.Errorf("while reading the database name: %w", err)
	}
	return loginName(group, db), nil
}

func loginName(group, database string) string {
	sum := sha256.Sum256([]byte(database))
	return group + "_" + hex.EncodeToString(sum[:5])
}

// Ensure creates both group roles and their logins if they do not exist, sets
// each login's password, and brings the grants up to date for the tables the
// database holds now. It is idempotent and runs in one transaction, so no
// secret column or security table is open between a schema-wide grant and its
// revoke. The apiserver and update_db call it at every start.
//
// It also installs the code guard (codeguard.go). A database user that may not
// create event triggers does not fail it: the guard is then off, and a warning
// says so.
func Ensure(ctx context.Context, dbpool *pgxpool.Pool) error {
	_, err := EnsureStatus(ctx, dbpool)
	return err
}

// EnsureStatus is Ensure, and says whether the code guard is on and what code
// the IDE login already owns.
func EnsureStatus(ctx context.Context, dbpool *pgxpool.Pool) (Status, error) {
	st, err := ensure(ctx, dbpool)
	if err != nil {
		return st, err
	}
	guard := "off"
	switch {
	case st.SwitchedOff && st.CodeGuard:
		guard = "on (" + CodeGuardSwitch + "=off could not remove it)"
	case st.SwitchedOff:
		guard = "off (disabled by " + CodeGuardSwitch + ")"
	case st.CodeGuard:
		guard = "on"
	}
	log.Printf("%s; IDE code guard %s", st.logins, guard)
	if st.SwitchedOff && !st.CodeGuard {
		how := "there was none to remove"
		if st.Removal != "" {
			how = st.Removal
		}
		log.Printf("Warning: IDE code guard is off, disabled by %s=off (%s). SQL run as %s can create a function, trigger or policy "+
			"that runs as the apiserver's database user when it reads or writes that login's tables. Unset %s to turn it back on at the next start",
			CodeGuardSwitch, how, IDE, CodeGuardSwitch)
	}
	if st.CodeGuardProblem != "" {
		if st.CodeGuard {
			log.Printf("Warning: IDE code guard: %s", st.CodeGuardProblem)
		} else {
			log.Printf("Warning: IDE code guard is off: %s. SQL run as %s (the Query Tool, Submit DDL, a runbook's ddl steps, the workspace's init scripts and reports) "+
				"can create a function, trigger or policy that runs as the apiserver's database user when it reads or writes that login's tables, "+
				"and change the security tables through it. Install the guard as a superuser: see the Developer's Guide, Design of the system tables",
				st.CodeGuardProblem, IDE)
		}
	}
	if st.ExportProblem != "" {
		log.Printf("Warning: %s", st.ExportProblem)
	}
	if code, err := ideCode(ctx, dbpool); err != nil {
		log.Printf("Warning: IDE code guard: %v", err)
	} else if len(code) > 0 {
		st.IDECode = code
		shown := code
		if len(shown) > 20 {
			shown = append(shown[:20:20], fmt.Sprintf("and %d more", len(code)-20))
		}
		log.Printf("Warning: %s owns %d object(s) whose code runs as whoever reads or writes its tables, the apiserver's database user included: %s. "+
			"They are left in place; review them, and drop those not needed as the apiserver's database user",
			IDE, len(code), strings.Join(shown, "; "))
	}
	return st, nil
}

func ensure(ctx context.Context, dbpool *pgxpool.Pool) (Status, error) {
	var st Status
	tx, err := dbpool.Begin(ctx)
	if err != nil {
		return st, fmt.Errorf("while setting up the restricted logins: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err = tx.Exec(ctx, fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", ensureLock)); err != nil {
		return st, fmt.Errorf("while setting up the restricted logins: %w", err)
	}
	// The migration creates jetsapi; a database set up in another order gets it
	// here, so the login table has somewhere to go.
	if _, err = tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS jetsapi"); err != nil {
		return st, fmt.Errorf("while creating the jetsapi schema: %w", err)
	}
	if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+LoginTable+` (
		login_role  TEXT PRIMARY KEY,
		password    TEXT NOT NULL,
		last_update TIMESTAMP NOT NULL DEFAULT now())`); err != nil {
		return st, fmt.Errorf("while creating %s: %w", LoginTable, err)
	}
	if _, err = tx.Exec(ctx, "REVOKE ALL ON "+LoginTable+" FROM PUBLIC"); err != nil {
		return st, fmt.Errorf("while closing %s: %w", LoginTable, err)
	}

	var database string
	if err = tx.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil {
		return st, fmt.Errorf("while reading the database name: %w", err)
	}
	logins := map[string]string{}
	for _, group := range []string{Reader, IDE} {
		login := loginName(group, database)
		logins[group] = login
		if err = ensureLogin(ctx, tx, group, login); err != nil {
			return st, err
		}
	}

	schemas, err := ownedSchemas(ctx, tx)
	if err != nil {
		return st, err
	}
	if err = grantReader(ctx, tx, schemas, logins[IDE]); err != nil {
		return st, err
	}
	exportProblem, err := grantIDE(ctx, tx, schemas)
	if err != nil {
		return st, err
	}
	if codeGuardSwitchedOff() {
		st, err = removeCodeGuard(ctx, tx)
	} else {
		st, err = installCodeGuard(ctx, tx)
	}
	st.ExportProblem = exportProblem
	if err != nil {
		return st, err
	}
	// Last, so the schema-wide grants above cannot reopen it.
	for _, group := range []string{Reader, IDE} {
		if _, err = tx.Exec(ctx, fmt.Sprintf("REVOKE ALL ON %s FROM %s", LoginTable, ident(group))); err != nil {
			return st, fmt.Errorf("while closing %s to %s: %w", LoginTable, group, err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return st, fmt.Errorf("while setting up the restricted logins: %w", err)
	}
	st.logins = fmt.Sprintf("Restricted logins %s (reads) and %s (Query Tool, Submit DDL, runbook ddl, workspace scripts) on schemas %v",
		logins[Reader], logins[IDE], schemas)
	return st, nil
}

// ErrNoLogins is GrantSchema's error when the group roles do not exist yet:
// Ensure has not run on this database, and when it does it grants on every
// schema there is, the new one included.
var ErrNoLogins = errors.New("the restricted logins are not set up yet (Ensure has not run)")

// GrantSchema gives both logins on schema what Ensure gives them on each schema
// it finds: the same statements (readerSchemaGrants, ideSchemaGrants), then the
// secret columns and the security tables taken back, in one transaction.
//
// It exists because Ensure runs at start-up and the default privileges it sets
// cover tables created later but not schemas: a schema created at run time,
// which UpdateTableSchema does, is otherwise out of both logins' reach until the
// next start. It returns ErrNoLogins when Ensure has not run, so a caller that
// may run first can log it and carry on.
func GrantSchema(ctx context.Context, dbpool *pgxpool.Pool, schema string) error {
	tx, err := dbpool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("while granting the restricted logins schema %s: %w", schema, err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", ensureLock)); err != nil {
		return fmt.Errorf("while granting the restricted logins schema %s: %w", schema, err)
	}
	var groups int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM pg_roles WHERE rolname = ANY($1)",
		[]string{Reader, IDE}).Scan(&groups); err != nil {
		return fmt.Errorf("while looking for the restricted logins: %w", err)
	}
	if groups < 2 {
		return ErrNoLogins
	}
	if err = execAll(ctx, tx, "granting "+Reader+" schema "+schema, readerSchemaGrants(schema)); err != nil {
		return err
	}
	if err = execAll(ctx, tx, "granting "+IDE+" schema "+schema, ideSchemaGrants(schema)); err != nil {
		return err
	}
	if err = withholdSecrets(ctx, tx); err != nil {
		return err
	}
	if err = closeSecurityTables(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("while granting the restricted logins schema %s: %w", schema, err)
	}
	return nil
}

// ensureLogin creates group (NOLOGIN) and login (a member of group and of
// nothing else) if they do not exist, makes the current user a member of the
// login, and sets the login's password from LoginTable, generating it the
// first time.
func ensureLogin(ctx context.Context, tx pgx.Tx, group, login string) error {
	var user string
	if err := tx.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil {
		return fmt.Errorf("while reading the database user: %w", err)
	}
	for _, role := range []string{group, login} {
		if err := ensureRole(ctx, tx, role); err != nil {
			return err
		}
	}
	var password string
	err := tx.QueryRow(ctx, "SELECT password FROM "+LoginTable+" WHERE login_role = $1", login).Scan(&password)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if password, err = newPassword(); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO "+LoginTable+" (login_role, password) VALUES ($1, $2)", login, password); err != nil {
			return fmt.Errorf("while recording the password of %s: %w", login, err)
		}
	case err != nil:
		return fmt.Errorf("while reading the password of %s: %w", login, err)
	}
	verifier, err := ScramVerifier(password)
	if err != nil {
		return err
	}
	// The password statement on its own, so an error cannot carry the verifier.
	if _, err = tx.Exec(ctx, fmt.Sprintf("ALTER ROLE %s WITH LOGIN PASSWORD '%s'", ident(login), verifier)); err != nil {
		if isCode(err, insufficientPrivilege) {
			return &MissingAdminError{Role: login, User: user, Err: err}
		}
		return fmt.Errorf("while setting the password of %s: %w", login, err)
	}
	for _, g := range []struct{ role, member string }{
		{group, login},
		// The apiserver's user: to cancel the login's statements and to own,
		// by membership, what the login creates.
		{login, user},
		// For the reader's SET LOCAL ROLE of releases before this one, which a
		// rolling deployment may still run for a minute.
		{group, user},
	} {
		if err = grantRole(ctx, tx, g.role, g.member, user); err != nil {
			return fmt.Errorf("while setting up the login %s: %w", login, err)
		}
	}
	return checkLogin(ctx, tx, group, login)
}

// The SQLSTATEs ensureRole, grantRole and ensureLogin tell apart.
const (
	insufficientPrivilege = "42501"
	duplicateObject       = "42710"
	uniqueViolation       = "23505"
)

// ensureRole creates role, NOLOGIN, if it does not exist. Two databases of one
// cluster can reach this at the same moment, and ensureLock does not stop them
// (it is per database): the second CREATE ROLE waits for the first and then
// fails on the duplicate, which here means the role exists, as wanted. The
// statement runs in a savepoint, so that failure does not abort the setup.
func ensureRole(ctx context.Context, tx pgx.Tx, role string) error {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists); err != nil {
		return fmt.Errorf("while looking for the role %s: %w", role, err)
	}
	if exists {
		return nil
	}
	if err := execTolerating(ctx, tx, "CREATE ROLE "+ident(role)+" NOLOGIN", duplicateObject, uniqueViolation); err != nil {
		return fmt.Errorf("while creating the role %s: %w", role, err)
	}
	return nil
}

// grantRole grants role to member, as user, the current user. A concurrent
// grant of the same membership from another database fails here on the
// duplicate, and is as good as this one. A user that may not grant role, which
// from PostgreSQL 16 is one without ADMIN OPTION on it, gets a MissingAdminError.
func grantRole(ctx context.Context, tx pgx.Tx, role, member, user string) error {
	stmt := fmt.Sprintf("GRANT %s TO %s", ident(role), ident(member))
	err := execTolerating(ctx, tx, stmt, uniqueViolation)
	switch {
	case err == nil:
		return nil
	case isCode(err, insufficientPrivilege):
		return &MissingAdminError{Role: role, User: user, Err: err}
	default:
		return fmt.Errorf("%s: %w", stmt, err)
	}
}

// MissingAdminError is Ensure's error when the apiserver's database user may
// not grant or alter a restricted role: from PostgreSQL 16, a user that holds
// CREATEROLE and is not a superuser needs ADMIN OPTION on a role to grant it,
// and has it only on the roles it created. The group roles are cluster-wide,
// so on a cluster holding several JetStore databases they were created by
// whichever database's apiserver set up first; another database's apiserver
// user, if it is a different user, lacks ADMIN OPTION until it is given it.
type MissingAdminError struct {
	Role string // the role User may not grant or alter
	User string // the apiserver's database user
	Err  error  // PostgreSQL's error
}

func (e *MissingAdminError) Error() string {
	return fmt.Sprintf("the database user %s may not grant or alter the role %s (%v): it needs ADMIN OPTION on it, "+
		"which a user holding CREATEROLE has only on the roles it created. The restricted roles are cluster-wide, so on a cluster "+
		"shared by several JetStore databases another database's user may have created them. Have a user holding ADMIN OPTION "+
		"on them (the user that created them, or a superuser) run: %s; then start again",
		e.User, e.Role, e.Err, e.Grant())
}

func (e *MissingAdminError) Unwrap() error { return e.Err }

// Grant is the one statement that gives User what it lacks: ADMIN OPTION on
// Role, or on both group roles when Role is one of them, since the second
// would otherwise fail at the next start.
func (e *MissingAdminError) Grant() string {
	roles := ident(e.Role)
	if e.Role == Reader || e.Role == IDE {
		roles = identList([]string{Reader, IDE})
	}
	return fmt.Sprintf("GRANT %s TO %s WITH ADMIN OPTION", roles, ident(e.User))
}

// execTolerating runs stmt in a savepoint, and takes an error with one of
// codes as success, rolling back to the savepoint so tx carries on.
func execTolerating(ctx context.Context, tx pgx.Tx, stmt string, codes ...string) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err = sp.Exec(ctx, stmt); err != nil {
		if rbErr := sp.Rollback(ctx); rbErr != nil {
			return errors.Join(err, rbErr)
		}
		if slices.ContainsFunc(codes, func(code string) bool { return isCode(err, code) }) {
			return nil
		}
		return err
	}
	return sp.Commit(ctx)
}

func isCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

// checkLogin refuses a login that could do more than its group: one holding an
// attribute that bypasses grants, or a member of any role but its group. The
// attributes are not set by ensureLogin, because before PostgreSQL 16 a user
// that is not a superuser may not name REPLICATION or BYPASSRLS even to turn
// them off; a login it created has none of them, and this says so if that
// stopped being true.
func checkLogin(ctx context.Context, tx pgx.Tx, group, login string) error {
	var privileged bool
	var others []string
	err := tx.QueryRow(ctx, `
		SELECT r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls,
		       ARRAY(SELECT g.rolname::text FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
		             WHERE m.member = r.oid AND g.rolname <> $2 ORDER BY 1)
		FROM pg_roles r WHERE r.rolname = $1`, login, group).Scan(&privileged, &others)
	if err != nil {
		return fmt.Errorf("while checking the login %s: %w", login, err)
	}
	if privileged {
		return fmt.Errorf("the login %s holds SUPERUSER, CREATEROLE, CREATEDB, REPLICATION or BYPASSRLS; remove it (ALTER ROLE %s NOSUPERUSER ...) and start again", login, login)
	}
	if len(others) > 0 {
		return fmt.Errorf("the login %s is a member of %v besides %s; revoke them and start again", login, others, group)
	}
	return nil
}

// grantReader gives Reader SELECT on every table in schemas, now and later,
// less the secret columns, and nothing in an extension's schema. ideLogin's
// tables are readable too: they are created by the IDE login, not by the
// current user, so they need a default of their own.
func grantReader(ctx context.Context, tx pgx.Tx, schemas []string, ideLogin string) error {
	role := ident(Reader)
	stmts := []string{
		"ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO " + role,
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s GRANT SELECT ON TABLES TO %s", ident(ideLogin), role),
	}
	for _, schema := range schemas {
		stmts = append(stmts, readerSchemaGrants(schema)...)
	}
	if err := execAll(ctx, tx, "granting "+Reader, stmts); err != nil {
		return err
	}
	return withholdSecrets(ctx, tx)
}

// readerSchemaGrants are Reader's grants on one schema.
func readerSchemaGrants(schema string) []string {
	s, role := ident(schema), ident(Reader)
	return []string{
		fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", s, role),
		fmt.Sprintf("GRANT SELECT ON ALL TABLES IN SCHEMA %s TO %s", s, role),
	}
}

// withholdSecrets takes the secret columns back from Reader, after a
// schema-wide grant gave them.
func withholdSecrets(ctx context.Context, tx pgx.Tx) error {
	for table, secrets := range SecretColumns {
		if err := withholdColumns(ctx, tx, Reader, table, secrets); err != nil {
			return err
		}
	}
	return nil
}

// grantIDE gives IDE what the free-SQL paths need on every table in schemas,
// now and later, then takes the security tables back to a read without their
// secret columns. It may create tables in every schema but jetsapi.
//
// It also grants IDE the export functions, and returns, as a problem to report
// rather than an error, those IDE still may not call after the grants
// (exportGrantProblem).
func grantIDE(ctx context.Context, tx pgx.Tx, schemas []string) (string, error) {
	role := ident(IDE)
	stmts := []string{
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES GRANT %s ON TABLES TO %s", ideTablePrivileges, role),
		"ALTER DEFAULT PRIVILEGES GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO " + role,
	}
	for _, schema := range schemas {
		stmts = append(stmts, ideSchemaGrants(schema)...)
	}
	if err := execAll(ctx, tx, "granting "+IDE, stmts); err != nil {
		return "", err
	}
	if err := closeSecurityTables(ctx, tx); err != nil {
		return "", err
	}
	// Aurora's export to S3, when the database offers it.
	funcs, err := exportFunctions(ctx, tx)
	if err != nil {
		return "", err
	}
	if err := execAll(ctx, tx, "granting "+IDE+" the export functions", exportGrants(funcs)); err != nil {
		return "", err
	}
	return exportGrantProblem(ctx, tx, funcs)
}

// ExportHint is what to add to a refusal of an export function's schema or
// function, so it points at the grant rather than at the report. Empty for any
// other error.
func ExportHint(err error) string {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		return ""
	}
	for _, ext := range ideExtensions {
		if strings.Contains(pgErr.Message, ext) {
			return fmt.Sprintf("%s may not call %s's functions: the apiserver and update_db grant them at their start, "+
				"and their start-up log says what to run when they cannot", IDE, ext)
		}
	}
	return ""
}

// exportFunction is a function of one of ideExtensions, and its schema.
type exportFunction struct {
	schema    string
	signature string // regprocedure: schema-qualified unless on the search path
	owner     string // the schema's owner
}

// exportFunctions lists the functions of ideExtensions, by their membership
// of the extension rather than by the extension's schema.
//
// The two differ. aws_s3 and aws_commons each create a schema of their own
// for their functions and are not relocatable, so pg_extension.extnamespace
// is whatever schema the search path put first when CREATE EXTENSION ran,
// public for jets_init_db.sql. Granting on extnamespace granted public, which
// IDE could use already, and never aws_s3: every report exporting to S3
// failed with "permission denied for schema aws_s3".
func exportFunctions(ctx context.Context, tx pgx.Tx) ([]exportFunction, error) {
	rows, err := tx.Query(ctx, `SELECT n.nspname, p.oid::regprocedure::text, pg_get_userbyid(n.nspowner)
		FROM pg_extension e
		JOIN pg_depend d ON d.refclassid = 'pg_extension'::regclass AND d.refobjid = e.oid
		                AND d.classid = 'pg_proc'::regclass AND d.deptype = 'e'
		JOIN pg_proc p ON p.oid = d.objid
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE e.extname = ANY($1)
		ORDER BY 1, 2`, ideExtensions)
	if err != nil {
		return nil, fmt.Errorf("while listing the export functions %s may call: %w", IDE, err)
	}
	funcs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (exportFunction, error) {
		var f exportFunction
		err := row.Scan(&f.schema, &f.signature, &f.owner)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("while listing the export functions %s may call: %w", IDE, err)
	}
	return funcs, nil
}

// exportGrants are IDE's grants on the export functions: the use of their
// schemas, and the call of each function. Each function is granted by name,
// not its schema's every function, so a member function in a shared schema
// such as public grants nothing else.
func exportGrants(funcs []exportFunction) []string {
	role := ident(IDE)
	var stmts []string
	var schemas []string
	for _, f := range funcs {
		if !slices.Contains(schemas, f.schema) {
			schemas = append(schemas, f.schema)
			stmts = append(stmts, fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", ident(f.schema), role))
		}
		stmts = append(stmts, fmt.Sprintf("GRANT EXECUTE ON FUNCTION %s TO %s", f.signature, role))
	}
	return stmts
}

// exportGrantProblem says which export functions IDE still may not call, or
// whose schema it may not use, after exportGrants ran, and what fixes it.
// Empty when there is none.
//
// A GRANT by a user that neither owns the object nor holds the privilege WITH
// GRANT OPTION does not fail: PostgreSQL warns "no privileges were granted"
// and goes on. On RDS and Aurora the extension's schemas belong to whoever
// created it, usually the master user, so an apiserver connecting as another
// user would grant nothing and say nothing. Checking the privileges, rather
// than the statements, finds that at the start.
func exportGrantProblem(ctx context.Context, tx pgx.Tx, funcs []exportFunction) (string, error) {
	var gaps []exportFunction
	for _, f := range funcs {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT has_schema_privilege($1, $2, 'USAGE') AND has_function_privilege($1, $3::regprocedure, 'EXECUTE')`,
			IDE, f.schema, f.signature).Scan(&ok); err != nil {
			return "", fmt.Errorf("while checking the export functions %s may call: %w", IDE, err)
		}
		if !ok {
			gaps = append(gaps, f)
		}
	}
	if len(gaps) == 0 {
		return "", nil
	}
	var user string
	if err := tx.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil {
		return "", fmt.Errorf("while checking the export functions %s may call: %w", IDE, err)
	}
	var schemas, owners []string
	for _, g := range gaps {
		if !slices.Contains(schemas, g.schema) {
			schemas = append(schemas, g.schema)
		}
		if !slices.Contains(owners, g.owner) {
			owners = append(owners, g.owner)
		}
	}
	return fmt.Sprintf("%s may not call %d export function(s) in schema %s, so a report or a Submit DDL that exports to S3 "+
		"fails with permission denied: the grants gave no privileges, because %s neither owns them nor holds them WITH GRANT OPTION. "+
		"Run, once, as %s (the owner): %s",
		IDE, len(gaps), strings.Join(schemas, ", "), user, strings.Join(owners, " or "), strings.Join(exportGrants(gaps), "; ")), nil
}

// ideTablePrivileges are the privileges IDE holds on the tables of its schemas.
const ideTablePrivileges = "SELECT, INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES"

// ideSchemaGrants are IDE's grants on one schema: it may create tables in every
// schema but jetsapi.
func ideSchemaGrants(schema string) []string {
	s, role := ident(schema), ident(IDE)
	stmts := []string{
		fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", s, role),
		fmt.Sprintf("GRANT %s ON ALL TABLES IN SCHEMA %s TO %s", ideTablePrivileges, s, role),
		fmt.Sprintf("REVOKE TRIGGER ON ALL TABLES IN SCHEMA %s FROM %s", s, role),
		fmt.Sprintf("GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA %s TO %s", s, role),
	}
	if schema == "jetsapi" {
		return append(stmts, fmt.Sprintf("REVOKE CREATE ON SCHEMA %s FROM %s", s, role))
	}
	return append(stmts, fmt.Sprintf("GRANT CREATE ON SCHEMA %s TO %s", s, role))
}

// closeSecurityTables takes the security tables back from IDE to a read without
// their secret columns, after a schema-wide grant gave them.
func closeSecurityTables(ctx context.Context, tx pgx.Tx) error {
	role := ident(IDE)
	for _, table := range SecurityTables {
		exists, err := tableExists(ctx, tx, table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if _, err = tx.Exec(ctx, fmt.Sprintf("REVOKE ALL ON %s FROM %s", qualified(table), role)); err != nil {
			return fmt.Errorf("while closing %s to %s: %w", table, IDE, err)
		}
		if secrets, ok := SecretColumns[table]; ok {
			if err = withholdColumns(ctx, tx, IDE, table, secrets); err != nil {
				return err
			}
		} else if _, err = tx.Exec(ctx, fmt.Sprintf("GRANT SELECT ON %s TO %s", qualified(table), role)); err != nil {
			return fmt.Errorf("while opening %s to %s: %w", table, IDE, err)
		}
	}
	return nil
}

// ownedSchemas are the schemas the current user owns, and public, less any
// schema an extension was installed into (other than public).
func ownedSchemas(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT n.nspname FROM pg_namespace n
		WHERE (n.nspowner = (SELECT oid FROM pg_roles WHERE rolname = current_user) OR n.nspname = 'public')
		  AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
		  AND (n.nspname = 'public' OR NOT EXISTS (SELECT 1 FROM pg_extension e WHERE e.extnamespace = n.oid))
		ORDER BY n.nspname`)
	if err != nil {
		return nil, fmt.Errorf("while listing the schemas the restricted logins reach: %w", err)
	}
	schemas, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while listing the schemas the restricted logins reach: %w", err)
	}
	return schemas, nil
}

// withholdColumns replaces role's table-wide SELECT on table with a grant on
// every column but secrets. A table that does not exist yet is skipped.
func withholdColumns(ctx context.Context, tx pgx.Tx, group, table string, secrets []string) error {
	exists, err := tableExists(ctx, tx, table)
	if err != nil || !exists {
		return err
	}
	rows, err := tx.Query(ctx, `
		SELECT attname FROM pg_attribute
		WHERE attrelid = $1::regclass AND attnum > 0 AND NOT attisdropped AND NOT (attname = ANY($2))
		ORDER BY attnum`, table, secrets)
	if err != nil {
		return fmt.Errorf("while listing the columns of %s: %w", table, err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("while listing the columns of %s: %w", table, err)
	}
	role, t := ident(group), qualified(table)
	stmts := []string{
		fmt.Sprintf("REVOKE SELECT ON %s FROM %s", t, role),
		fmt.Sprintf("REVOKE SELECT (%s) ON %s FROM %s", identList(secrets), t, role),
	}
	if len(columns) > 0 {
		stmts = append(stmts, fmt.Sprintf("GRANT SELECT (%s) ON %s TO %s", identList(columns), t, role))
	}
	return execAll(ctx, tx, "withholding the secret columns of "+table+" from "+group, stmts)
}

// Open opens a pool on the same server and database as base, connected as
// group's login with the password in LoginTable, and checks it connects, within
// openTimeout. Ensure must have run.
func Open(ctx context.Context, base *pgxpool.Pool, group string, maxConns int32) (*pgxpool.Pool, error) {
	login, err := LoginName(ctx, base, group)
	if err != nil {
		return nil, err
	}
	var password string
	if err = base.QueryRow(ctx, "SELECT password FROM "+LoginTable+" WHERE login_role = $1", login).Scan(&password); err != nil {
		return nil, fmt.Errorf("while reading the password of %s (has the apiserver or update_db set it up?): %w", login, err)
	}
	cfg := base.Config()
	cfg.ConnConfig.User = login
	cfg.ConnConfig.Password = password
	params := map[string]string{}
	for k, v := range cfg.ConnConfig.RuntimeParams {
		params[k] = v
	}
	params["application_name"] = "jetstore_" + group
	cfg.ConnConfig.RuntimeParams = params
	cfg.MaxConns = maxConns
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("while opening the %s login: %w", login, err)
	}
	pctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	if err = pool.Ping(pctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("while connecting as %s: %w", login, err)
	}
	return pool, nil
}

// openTimeout bounds Open's login, as dbutils.OpenPool bounds its own, so that
// a database that does not answer fails the caller rather than waiting on the
// operating system's TCP timeout: the apiserver's callers pass
// context.Background. A variable so that a test need not wait for it.
var openTimeout = dbutils.OpenPoolTimeout

// newPassword is 32 random bytes, URL-safe base64: ASCII, so SASLprep leaves it
// as it is.
func newPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("while generating a password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ScramVerifier is the SCRAM-SHA-256 verifier PostgreSQL stores for password
// (RFC 5802, RFC 7677), in the form ALTER ROLE ... PASSWORD accepts as already
// encrypted: SCRAM-SHA-256$<iterations>:<salt>$<StoredKey>:<ServerKey>, with
// 4096 iterations and a random 16-byte salt, as PostgreSQL computes it. A
// statement carrying it carries nothing a login can use, so a server log that
// records the statement (log_statement ddl or all, or the statement of an
// error, log_min_error_statement) does not record the password.
//
// The password must be ASCII. PostgreSQL normalises a password with SASLprep
// before deriving its keys, and so do the clients (pgx, libpq); SASLprep leaves
// ASCII as it is, so for ASCII the verifier computed here is the one the server
// would compute. Rather than carry a SASLprep that might disagree with the
// server's on some other character, the rest are refused, and the error quotes
// nothing of the password.
func ScramVerifier(password string) (string, error) {
	for i := 0; i < len(password); i++ {
		if password[i] >= 0x80 {
			return "", errors.New("the password is not ASCII, so its SCRAM verifier would depend on SASLprep; refusing to compute it")
		}
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("while generating a salt: %w", err)
	}
	return scramVerifierWithSalt(password, salt, 4096)
}

func scramVerifierWithSalt(password string, salt []byte, iterations int) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("while deriving the password key: %w", err)
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	clientKey := mac(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := mac(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(storedKey[:]), b64(serverKey)), nil
}

func tableExists(ctx context.Context, tx pgx.Tx, table string) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
		return false, fmt.Errorf("while looking for %s: %w", table, err)
	}
	return exists, nil
}

func execAll(ctx context.Context, tx pgx.Tx, what string, stmts []string) error {
	for _, stmt := range stmts {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("while %s (%s): %w", what, stmt, err)
		}
	}
	return nil
}

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }

func qualified(table string) string {
	schema, name, _ := strings.Cut(table, ".")
	return pgx.Identifier{schema, name}.Sanitize()
}

func identList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = ident(n)
	}
	return strings.Join(quoted, ", ")
}
