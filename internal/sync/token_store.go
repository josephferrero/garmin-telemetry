package sync

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/josephferrero/garmin-personal-go"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// SQLiteTokenStore implements garmin.TokenStore backed by encrypted SQLite auth_state.
type SQLiteTokenStore struct {
	store *db.Store
	vault *crypto.Vault
}

// NewSQLiteTokenStore creates a SQLiteTokenStore.
func NewSQLiteTokenStore(store *db.Store, vault *crypto.Vault) *SQLiteTokenStore {
	return &SQLiteTokenStore{store: store, vault: vault}
}

// Load decrypts and returns the cached Bearer JWT from auth_state.
func (s *SQLiteTokenStore) Load(ctx context.Context) (garmin.Token, error) {
	st, err := s.store.GetAuthState(ctx)
	if errors.Is(err, sql.ErrNoRows) || len(st.AccessTokenEnc) == 0 {
		return garmin.Token{}, nil
	}
	if err != nil {
		return garmin.Token{}, err
	}
	plain, err := s.vault.Decrypt(st.AccessTokenEnc)
	if err != nil {
		return garmin.Token{}, nil
	}
	var exp time.Time
	if st.AccessTokenExp > 0 {
		exp = time.Unix(st.AccessTokenExp, 0).UTC()
	}
	return garmin.Token{AccessToken: string(plain), ExpiresAt: exp}, nil
}

// Save encrypts and persists the Bearer JWT into auth_state.
func (s *SQLiteTokenStore) Save(ctx context.Context, tok garmin.Token) error {
	enc, err := s.vault.Encrypt([]byte(tok.AccessToken))
	if err != nil {
		return err
	}
	var exp int64
	if !tok.ExpiresAt.IsZero() {
		exp = tok.ExpiresAt.Unix()
	}
	return s.store.UpdateAccessToken(ctx, enc, exp)
}

// Clear wipes the cached JWT from auth_state.
func (s *SQLiteTokenStore) Clear(ctx context.Context) error {
	return s.store.UpdateAccessToken(ctx, nil, 0)
}
