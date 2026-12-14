package db

import (
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound is returned when a lookup finds nothing.
var ErrNotFound = errors.New("not found")

// Store gives typed CRUD access to the database.
type Store struct {
	DB *DB
}

// NewStore wraps an open database.
func NewStore(db *DB) *Store { return &Store{DB: db} }

func newID() string { return uuid.NewString() }

type scanner interface {
	Scan(dest ...interface{}) error
}

// ---------- users ----------

func (s *Store) CreateUser(username, passwordHash, role, authProvider, oidcSubject string) (*User, error) {
	u := &User{
		ID:           newID(),
		Username:     username,
		PasswordHash: passwordHash,
		Role:         role,
		AuthProvider: authProvider,
		OIDCSubject:  oidcSubject,
		CreatedAt:    now(),
		UpdatedAt:    now(),
	}
	_, err := s.DB.Exec(`INSERT INTO users (id, username, password_hash, role, auth_provider, oidc_subject, disabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		u.ID, u.Username, u.PasswordHash, u.Role, u.AuthProvider, u.OIDCSubject,
		u.CreatedAt.UTC().Format(timeRFC3339Nano), u.UpdatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return u, nil
}

const userCols = `id, username, password_hash, role, auth_provider, oidc_subject, disabled, created_at, updated_at`

func scanUser(row scanner) (*User, error) {
	var (
		u        User
		disabled int
		ca, ua   string
	)
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.AuthProvider,
		&u.OIDCSubject, &disabled, &ca, &ua)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.Disabled = disabled != 0
	u.CreatedAt = parseTime(ca)
	u.UpdatedAt = parseTime(ua)
	return &u, nil
}

func (s *Store) GetUser(id string) (*User, error) {
	return scanUser(s.DB.QueryRow(`SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

func (s *Store) GetUserByUsername(username string) (*User, error) {
	return scanUser(s.DB.QueryRow(`SELECT `+userCols+` FROM users WHERE username = ?`, username))
}

func (s *Store) GetUserByOIDCSubject(subject string) (*User, error) {
	return scanUser(s.DB.QueryRow(`SELECT `+userCols+` FROM users WHERE oidc_subject = ?`, subject))
}

func (s *Store) ListUsers() ([]*User, error) {
	rows, err := s.DB.Query(`SELECT ` + userCols + ` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) UpdateUserPassword(id, passwordHash string) error {
	_, err := s.DB.Exec(`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash, now().UTC().Format(timeRFC3339Nano), id)
	return err
}

func (s *Store) UpdateUserRole(id, role string) error {
	_, err := s.DB.Exec(`UPDATE users SET role = ?, updated_at = ? WHERE id = ?`,
		role, now().UTC().Format(timeRFC3339Nano), id)
	return err
}

func (s *Store) SetUserDisabled(id string, disabled bool) error {
	d := 0
	if disabled {
		d = 1
	}
	_, err := s.DB.Exec(`UPDATE users SET disabled = ?, updated_at = ? WHERE id = ?`,
		d, now().UTC().Format(timeRFC3339Nano), id)
	return err
}

func (s *Store) DeleteUser(id string) error {
	_, err := s.DB.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

// ---------- sessions ----------

func (s *Store) CreateSession(id, userID string, expiresAt time.Time) error {
	_, err := s.DB.Exec(`INSERT INTO sessions (id, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		id, userID, now().UTC().Format(timeRFC3339Nano), expiresAt.UTC().Format(timeRFC3339Nano))
	return err
}

func (s *Store) GetSession(id string) (*Session, error) {
	var sess Session
	var ca, ea string
	err := s.DB.QueryRow(`SELECT id, user_id, created_at, expires_at FROM sessions WHERE id = ?`, id).
		Scan(&sess.ID, &sess.UserID, &ca, &ea)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sess.CreatedAt = parseTime(ca)
	sess.ExpiresAt = parseTime(ea)
	return &sess, nil
}

func (s *Store) DeleteSession(id string) error {
	_, err := s.DB.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteExpiredSessions(now time.Time) error {
	_, err := s.DB.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now.UTC().Format(timeRFC3339Nano))
	return err
}

func (s *Store) ListSessionsByUser(userID string) ([]*Session, error) {
	rows, err := s.DB.Query(`SELECT id, user_id, created_at, expires_at FROM sessions WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		var sess Session
		var ca, ea string
		if err := rows.Scan(&sess.ID, &sess.UserID, &ca, &ea); err != nil {
			return nil, err
		}
		sess.CreatedAt = parseTime(ca)
		sess.ExpiresAt = parseTime(ea)
		out = append(out, &sess)
	}
	return out, rows.Err()
}

// CountAdmins returns the number of enabled admin users.
func (s *Store) CountAdmins() (int, error) {
	var n int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE role = ? AND disabled = 0`, RoleAdmin).Scan(&n)
	return n, err
}
