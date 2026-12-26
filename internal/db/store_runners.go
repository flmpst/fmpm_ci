package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ---------- pair tokens ----------

func (s *Store) CreatePairToken(id, tokenHash, label, createdBy string, expiresAt time.Time) (*PairToken, error) {
	pt := &PairToken{
		ID:        id,
		TokenHash: tokenHash,
		Label:     label,
		CreatedBy: createdBy,
		CreatedAt: now(),
		ExpiresAt: expiresAt,
	}
	_, err := s.DB.Exec(`INSERT INTO pair_tokens (id, token_hash, label, created_by, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		pt.ID, pt.TokenHash, pt.Label, pt.CreatedBy,
		pt.CreatedAt.UTC().Format(timeRFC3339Nano), pt.ExpiresAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return pt, nil
}

func scanPairToken(row scanner) (*PairToken, error) {
	var (
		pt                PairToken
		ca, ea            string
		usedAt, revokedAt sql.NullString
	)
	err := row.Scan(&pt.ID, &pt.TokenHash, &pt.Label, &pt.CreatedBy, &ca, &ea, &usedAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	pt.CreatedAt = parseTime(ca)
	pt.ExpiresAt = parseTime(ea)
	if usedAt.Valid && usedAt.String != "" {
		t := parseTime(usedAt.String)
		pt.UsedAt = &t
	}
	if revokedAt.Valid && revokedAt.String != "" {
		t := parseTime(revokedAt.String)
		pt.RevokedAt = &t
	}
	return &pt, nil
}

const pairTokenCols = `id, token_hash, label, created_by, created_at, expires_at, used_at, revoked_at`

func (s *Store) GetPairToken(id string) (*PairToken, error) {
	return scanPairToken(s.DB.QueryRow(`SELECT `+pairTokenCols+` FROM pair_tokens WHERE id = ?`, id))
}

func (s *Store) GetPairTokenByHash(hash string) (*PairToken, error) {
	return scanPairToken(s.DB.QueryRow(`SELECT `+pairTokenCols+` FROM pair_tokens WHERE token_hash = ?`, hash))
}

func (s *Store) ListPairTokens() ([]*PairToken, error) {
	rows, err := s.DB.Query(`SELECT ` + pairTokenCols + ` FROM pair_tokens ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PairToken
	for rows.Next() {
		pt, err := scanPairToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

func (s *Store) MarkPairTokenUsed(id string) error {
	res, err := s.DB.Exec(`UPDATE pair_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL`,
		now().UTC().Format(timeRFC3339Nano), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) RevokePairToken(id string) error {
	_, err := s.DB.Exec(`UPDATE pair_tokens SET revoked_at = ? WHERE id = ?`,
		now().UTC().Format(timeRFC3339Nano), id)
	return err
}

func (s *Store) DeleteExpiredPairTokens(before time.Time) error {
	_, err := s.DB.Exec(`DELETE FROM pair_tokens WHERE expires_at < ?`, before.UTC().Format(timeRFC3339Nano))
	return err
}

// ---------- runners ----------

func (s *Store) CreateRunner(name, apiKeyHash string, labels, capabilities []string, arch string) (*Runner, error) {
	if labels == nil {
		labels = []string{}
	}
	if capabilities == nil {
		capabilities = []string{}
	}
	lj, _ := json.Marshal(labels)
	cj, _ := json.Marshal(capabilities)
	r := &Runner{
		ID:              newID(),
		Name:            name,
		APIKeyHash:      apiKeyHash,
		Labels:          labels,
		Capabilities:    capabilities,
		Arch:            arch,
		Status:          RunnerOffline,
		LastHeartbeatAt: time.Time{},
		CreatedAt:       now(),
	}
	_, err := s.DB.Exec(`INSERT INTO runners (id, name, api_key_hash, labels, arch, capabilities, status, last_heartbeat_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.APIKeyHash, string(lj), r.Arch, string(cj), r.Status, "",
		r.CreatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return r, nil
}

const runnerCols = `id, name, api_key_hash, labels, arch, capabilities, status, last_heartbeat_at, created_at`

func scanRunner(row scanner) (*Runner, error) {
	var (
		r          Runner
		lj, cj, hb string
		createdAt  string
	)
	err := row.Scan(&r.ID, &r.Name, &r.APIKeyHash, &lj, &r.Arch, &cj, &r.Status, &hb, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(lj), &r.Labels)
	_ = json.Unmarshal([]byte(cj), &r.Capabilities)
	if r.Labels == nil {
		r.Labels = []string{}
	}
	if r.Capabilities == nil {
		r.Capabilities = []string{}
	}
	r.LastHeartbeatAt = parseTime(hb)
	r.CreatedAt = parseTime(createdAt)
	return &r, nil
}

func (s *Store) GetRunner(id string) (*Runner, error) {
	return scanRunner(s.DB.QueryRow(`SELECT `+runnerCols+` FROM runners WHERE id = ?`, id))
}

func (s *Store) GetRunnerByName(name string) (*Runner, error) {
	return scanRunner(s.DB.QueryRow(`SELECT `+runnerCols+` FROM runners WHERE name = ?`, name))
}

func (s *Store) GetRunnerByAPIKeyHash(hash string) (*Runner, error) {
	return scanRunner(s.DB.QueryRow(`SELECT `+runnerCols+` FROM runners WHERE api_key_hash = ?`, hash))
}

func (s *Store) ListRunners() ([]*Runner, error) {
	rows, err := s.DB.Query(`SELECT ` + runnerCols + ` FROM runners ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Runner
	for rows.Next() {
		r, err := scanRunner(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateRunnerHeartbeat(id string, at time.Time) error {
	_, err := s.DB.Exec(`UPDATE runners SET last_heartbeat_at = ?, status = ? WHERE id = ?`,
		at.UTC().Format(timeRFC3339Nano), RunnerOnline, id)
	return err
}

func (s *Store) SetRunnerStatus(id, status string) error {
	_, err := s.DB.Exec(`UPDATE runners SET status = ? WHERE id = ?`, status, id)
	return err
}

func (s *Store) UpdateRunnerAPIKey(id, newHash string) error {
	_, err := s.DB.Exec(`UPDATE runners SET api_key_hash = ? WHERE id = ?`, newHash, id)
	return err
}

func (s *Store) UpdateRunnerMeta(id string, labels, capabilities []string, arch string) error {
	lj, _ := json.Marshal(labels)
	cj, _ := json.Marshal(capabilities)
	_, err := s.DB.Exec(`UPDATE runners SET labels = ?, capabilities = ?, arch = ? WHERE id = ?`,
		string(lj), string(cj), arch, id)
	return err
}

func (s *Store) DeleteRunner(id string) error {
	_, err := s.DB.Exec(`DELETE FROM runners WHERE id = ?`, id)
	return err
}

// MarkRunnersOffline flips runners with stale heartbeats to offline and
// returns their ids so the scheduler can recover their in-flight jobs.
func (s *Store) MarkRunnersOffline(before time.Time) ([]string, error) {
	rows, err := s.DB.Query(`SELECT id FROM runners WHERE status = ? AND last_heartbeat_at <> '' AND last_heartbeat_at < ?`,
		RunnerOnline, before.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	for _, id := range ids {
		if err := s.SetRunnerStatus(id, RunnerOffline); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
