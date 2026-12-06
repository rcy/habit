package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/syntax"
	_ "modernc.org/sqlite"
)

// sqliteAuthStore persists OAuth sessions (tokens, DPoP keys) and in-flight
// auth requests so logins survive restarts. Implements oauth.ClientAuthStore.
type sqliteAuthStore struct {
	db *sql.DB
}

var _ oauth.ClientAuthStore = (*sqliteAuthStore)(nil)

func newSQLiteAuthStore(file string) (*sqliteAuthStore, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", file+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		create table if not exists oauth_sessions (
			did        text not null,
			session_id text not null,
			data       text not null,
			updated_at integer not null,
			primary key (did, session_id)
		);
		create table if not exists oauth_requests (
			state      text primary key,
			data       text not null,
			created_at integer not null
		);
	`)
	if err != nil {
		return nil, fmt.Errorf("create tables: %w", err)
	}
	return &sqliteAuthStore{db: db}, nil
}

func (s *sqliteAuthStore) Close() error { return s.db.Close() }

func (s *sqliteAuthStore) GetSession(ctx context.Context, did syntax.DID, sessionID string) (*oauth.ClientSessionData, error) {
	var data string
	err := s.db.QueryRowContext(ctx, `select data from oauth_sessions where did = ? and session_id = ?`, did.String(), sessionID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session not found")
	}
	if err != nil {
		return nil, err
	}
	var sess oauth.ClientSessionData
	if err := json.Unmarshal([]byte(data), &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

func (s *sqliteAuthStore) SaveSession(ctx context.Context, sess oauth.ClientSessionData) error {
	data, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		insert into oauth_sessions (did, session_id, data, updated_at) values (?, ?, ?, ?)
		on conflict (did, session_id) do update set data = excluded.data, updated_at = excluded.updated_at`,
		sess.AccountDID.String(), sess.SessionID, string(data), time.Now().Unix())
	return err
}

func (s *sqliteAuthStore) DeleteSession(ctx context.Context, did syntax.DID, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `delete from oauth_sessions where did = ? and session_id = ?`, did.String(), sessionID)
	return err
}

func (s *sqliteAuthStore) GetAuthRequestInfo(ctx context.Context, state string) (*oauth.AuthRequestData, error) {
	var data string
	err := s.db.QueryRowContext(ctx, `select data from oauth_requests where state = ?`, state).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("auth request not found")
	}
	if err != nil {
		return nil, err
	}
	var info oauth.AuthRequestData
	if err := json.Unmarshal([]byte(data), &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (s *sqliteAuthStore) SaveAuthRequestInfo(ctx context.Context, info oauth.AuthRequestData) error {
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	// Garbage-collect abandoned login attempts while we're here.
	if _, err := s.db.ExecContext(ctx, `delete from oauth_requests where created_at < ?`, time.Now().Add(-time.Hour).Unix()); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `insert into oauth_requests (state, data, created_at) values (?, ?, ?)`,
		info.State, string(data), time.Now().Unix())
	return err
}

func (s *sqliteAuthStore) DeleteAuthRequestInfo(ctx context.Context, state string) error {
	_, err := s.db.ExecContext(ctx, `delete from oauth_requests where state = ?`, state)
	return err
}
