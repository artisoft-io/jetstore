package user

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/badoux/checkmail"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

var AdminEmail string

type User struct {
	Name           string    `json:"name"`
	Email          string    `json:"user_email"`
	Password       string    `json:"password"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Token          string    `json:"token"`
	DevMode        string    `json:"dev_mode"`
	roles          map[string]bool
	capabilities   map[string]bool
	IsActive       int        `json:"is_active"`
	UserGitProfile GitProfile `json:"gitProfile"`
}

// JetStore Capabilities:
//  - jetstore_read: Read access from ui
// 	- client_config: Add, modify client configuration
//	- workspace_ide: Access workspace IDE screens and functions, including query tool and git functions
//	- run_pipelines: Load files and run pipelines
//  - user_profile:  Update user profile
//  - infer_server_admin: Start & stop the Infer Server and manage its models
//  - user_admin: Administer users (update/users, delete/users), never the admin's own row
//  - delete_session: Delete a session completely
//  - pipeline_hold: Put pipeline starts on hold and release them (jets/pipelinehold)
//  - hub_view: See a hub's fleet of spokes (jets/hub/contract)
//  - hub_request: Propose a runbook run to a spoke from a hub (jets/hub/contract)
// NOTE: role_capability table is initialized in jets_init_db.sql, which lists them all

func NewUser(email string) *User {
	u := User{Email: email}
	u.roles = make(map[string]bool)
	u.capabilities = make(map[string]bool)
	return &u
}

func Hash(password string) ([]byte, error) {
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

func VerifyPassword(hashedPassword, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password))
}

func (u *User) IsAdmin() bool {
	return u.Email == AdminEmail
}

func (u *User) GetCapabilities() []string {
	keys := make([]string, 0, len(u.capabilities))
	for k := range u.capabilities {
		keys = append(keys, k)
	}
	return keys
}

func (u *User) HasCapability(capability string) bool {
	if capability == "" {
		return false
	}
	if u.IsAdmin() {
		return true
	}
	return u.capabilities[capability]
}

func (u *User) BeforeSave() error {
	hashedPassword, err := Hash(u.Password)
	if err != nil {
		return err
	}
	u.Password = string(hashedPassword)
	return nil
}

func (u *User) Prepare() {
	u.Name = html.EscapeString(strings.TrimSpace(u.Name))
	u.Email = html.EscapeString(strings.TrimSpace(u.Email))
	u.CreatedAt = time.Now()
	u.UpdatedAt = time.Now()
}

func (u *User) Validate(action string) error {
	switch strings.ToLower(action) {
	case "login":
		if u.Password == "" {
			return errors.New("required Password")
		}
		if u.Email == "" {
			return errors.New("required Email")
		}
		// A login is checked against the database, not against an email format:
		// the built-in administrator's login need not be an email (-adminEmail
		// defaults to "admin"), and a login nobody registered fails the lookup
		// in Server.Login like any other. Registration still requires an email
		// (the default case below). 2026-10-11.
		return nil

	default:
		if u.IsAdmin() {
			return errors.New("login Reserved for Administrator")
		}
		if u.Name == "" {
			return errors.New("required Name")
		}
		if u.Password == "" {
			return errors.New("required Password")
		}
		//* check that password pass test
		hasDigit, _ := regexp.MatchString("[0-9]", u.Password)
		hasUpper, _ := regexp.MatchString("[A-Z]", u.Password)
		hasLower, _ := regexp.MatchString("[a-z]", u.Password)
		hasSpecial, _ := regexp.MatchString(`[!@#$%^&*()_+-=\[\]{}|']`, u.Password)
		if !hasDigit || !hasUpper || !hasLower || !hasSpecial || len(u.Password) < 14 {
			return errors.New("invalid Password")
		}
		if u.Email == "" {
			return errors.New("required Email")
		}
		if err := checkmail.ValidateFormat(u.Email); err != nil {
			return errors.New("invalid Email")
		}
		return nil
	}
}

func (u *User) InsertUser(dbpool *pgxpool.Pool) error {
	// hash the password
	err := u.BeforeSave()
	if err != nil {
		log.Println("while hashing user's password before save in db:", err)
		return errors.New("unknown error while saving user")
	}
	// insert in db, unless an account has this login in another letter case: a
	// sign-in ignores case (GetUserByLogin), so the two would be one login. The
	// answer is an exact duplicate's, which the primary key refuses.
	stmt := `INSERT INTO jetsapi.users (name, user_email, password)
		SELECT $1, $2, $3
		WHERE NOT EXISTS (SELECT 1 FROM jetsapi.users WHERE lower(user_email) = lower($2))`
	tag, err := dbpool.Exec(context.Background(), stmt, u.Name, u.Email, u.Password)
	if err == nil && tag.RowsAffected() == 0 {
		err = fmt.Errorf("the login %q exists already, letter case aside", u.Email)
	}
	if err != nil {
		log.Println("while inserting in db:", err)
		return errors.New("unknown error while saving user")
	}
	return nil
}

// GetUserByLogin returns the user a sign-in names. Letter case does not matter,
// so the user returned carries the login as it is stored, and it is that spelling
// the token and every later lookup use (GetUserByEmail, IsAdmin: both exact).
//
// The login typed exactly wins. It has to: two accounts differing only in case
// could be registered until 2026-12-23, and each must still reach its own. A
// login that matches several such accounts and none exactly names no one.
func GetUserByLogin(dbpool *pgxpool.Pool, login string) (*User, error) {
	rows, err := dbpool.Query(context.Background(),
		`SELECT user_email FROM jetsapi.users WHERE lower(user_email) = lower($1)`, login)
	if err != nil {
		log.Println("while looking up a login in db:", err)
		return nil, errors.New("invalid user or password")
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		log.Println("while looking up a login in db:", err)
		return nil, errors.New("invalid user or password")
	}
	switch {
	case slices.Contains(stored, login):
		return GetUserByEmail(dbpool, login)
	case len(stored) == 1:
		return GetUserByEmail(dbpool, stored[0])
	case len(stored) > 1:
		log.Printf("the login %q matches %d accounts that differ only in letter case, and none exactly", login, len(stored))
	}
	return nil, errors.New("invalid user or password")
}

func GetUserByEmail(dbpool *pgxpool.Pool, email string) (*User, error) {
	// select from db
	u := NewUser(email)
	encryptedRoles := make([]string, 0)
	stmt := `SELECT name, password, encrypted_roles, is_active, git_name, git_email, git_handle 
					 FROM jetsapi.users 
					 WHERE user_email = $1`
	err := dbpool.QueryRow(context.Background(), stmt, u.Email).
		Scan(&u.Name, &u.Password, &encryptedRoles, &u.IsActive,
			&u.UserGitProfile.Name,
			&u.UserGitProfile.Email,
			&u.UserGitProfile.GitHandle)
	if err != nil {
		log.Println("while select user by user_email from db:", err)
		return nil, errors.New("invalid user or password")
	}
	if u.IsAdmin() {
		u.capabilities["client_config"] = true
		u.capabilities["workspace_ide"] = true
		u.capabilities["run_pipelines"] = true
		return u, nil
	}
	// Decrypt user's role and map it to capabilities
	// @**@ profile read Decrypt user's role and map it to capabilities

	for _, role := range encryptedRoles {
		u.roles[role] = true
	}
	if len(u.roles) > 0 {
		// The roles are bound, not spliced into the statement. They are whatever
		// update/users last wrote, and since that statement moved from the admin
		// alone to the user_admin capability (2026-11-07) a role name is input
		// from a user other than the admin: spliced in quotes, a role containing
		// a quote would be SQL run on every request its holder makes.
		stmt = "SELECT capability FROM jetsapi.role_capability WHERE role = ANY($1)"
		rows, err := dbpool.Query(context.Background(), stmt, encryptedRoles)
		if err != nil {
			log.Println("while select user by user_email from db:", err)
			return nil, errors.New("error retreiving roles")
		}
		defer rows.Close()
		var capability string
		for rows.Next() {
			if err := rows.Scan(&capability); err != nil {
				log.Println("while scanning capability from db:", err)
				return nil, errors.New("error retreiving capabilities")
			}
			u.capabilities[capability] = true
		}
	}

	return u, nil
}

func GetUserByToken(dbpool *pgxpool.Pool, token string) (*User, error) {
	// Get user info
	userEmail, err := ExtractTokenID(token)
	if err != nil {
		log.Println("while ExtractTokenID", err.Error())
		err = errors.New("error: unauthorized, cannot extract user email from token")
		return nil, err
	}
	user, err := GetUserByEmail(dbpool, userEmail)
	if err != nil {
		log.Println("while GetUserByEmail", err.Error())
		err = errors.New("error: unauthorized, cannot get user info")
		return nil, err
	}
	return user, nil
}
