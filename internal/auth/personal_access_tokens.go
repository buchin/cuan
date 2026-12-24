package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const PersonalAccessTokenPrefix = "cuan_pat_"

// PersonalAccessToken represents a revocable long-lived bearer token for API,
// CLI, and MCP access without copying short-lived browser cookies.
// Only the SHA-256 hash and a short display prefix are persisted.
type PersonalAccessToken struct {
	ID          string     `json:"id"`
	OwnerID     string     `json:"owner_id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	TokenHash   string     `json:"-"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// CreatePersonalAccessTokenRequest is the JSON payload to mint a new token.
type CreatePersonalAccessTokenRequest struct {
	Name          string `json:"name"`
	ExpiresInDays int    `json:"expires_in_days,omitempty"`
}

// CreatePersonalAccessTokenResponse returns the plaintext token once.
type CreatePersonalAccessTokenResponse struct {
	Token string              `json:"token"`
	Item  PersonalAccessToken `json:"item"`
}

var ErrPersonalAccessTokenNotFound = errors.New("personal access token not found")

// PersonalAccessTokenStore is an optional Store extension implemented by
// DBStore and MemoryStore so existing custom Store implementations keep compiling.
type PersonalAccessTokenStore interface {
	CreatePersonalAccessToken(ctx context.Context, token *PersonalAccessToken) error
	GetPersonalAccessTokenByHash(ctx context.Context, tokenHash string) (*PersonalAccessToken, *Owner, error)
	ListPersonalAccessTokens(ctx context.Context, ownerID string) ([]*PersonalAccessToken, error)
	RevokePersonalAccessToken(ctx context.Context, ownerID, id string, revokedAt time.Time) error
	TouchPersonalAccessToken(ctx context.Context, id string, usedAt time.Time) error
}

func (s *Service) patStore() (PersonalAccessTokenStore, error) {
	ps, ok := s.store.(PersonalAccessTokenStore)
	if !ok {
		return nil, fmt.Errorf("personal access tokens are not supported by this auth store")
	}
	return ps, nil
}

// CreatePersonalAccessToken mints a new cryptographically random cuan_pat_...
// token for the given active owner and returns its metadata plus the plaintext
// token once.
func (s *Service) CreatePersonalAccessToken(ctx context.Context, ownerID, name string, expiresInDays int) (*PersonalAccessToken, string, error) {
	ps, err := s.patStore()
	if err != nil {
		return nil, "", err
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 120 {
		return nil, "", fmt.Errorf("%w: token name must be 1-120 characters", ErrInvalidInput)
	}
	if expiresInDays < 0 || expiresInDays > 3650 {
		return nil, "", fmt.Errorf("%w: expires_in_days must be between 0 and 3650", ErrInvalidInput)
	}
	owner, err := s.store.GetOwnerByID(ctx, ownerID)
	if err != nil || owner == nil || !owner.IsActive {
		return nil, "", ErrUnauthorized
	}

	secret, err := generateRandomHex(32)
	if err != nil {
		return nil, "", fmt.Errorf("generate personal access token: %w", err)
	}
	rawToken := PersonalAccessTokenPrefix + secret
	tokenID, err := generateRandomHex(8)
	if err != nil {
		return nil, "", fmt.Errorf("generate token id: %w", err)
	}

	now := time.Now().UTC()
	var expiresAt *time.Time
	if expiresInDays > 0 {
		exp := now.Add(time.Duration(expiresInDays) * 24 * time.Hour)
		expiresAt = &exp
	}
	item := &PersonalAccessToken{
		ID:          "pat_" + tokenID,
		OwnerID:     owner.ID,
		Name:        name,
		TokenPrefix: rawToken[:len(PersonalAccessTokenPrefix)+8],
		TokenHash:   HashToken(rawToken),
		ExpiresAt:   expiresAt,
		CreatedAt:   now,
	}
	if err := ps.CreatePersonalAccessToken(ctx, item); err != nil {
		return nil, "", fmt.Errorf("persist personal access token: %w", err)
	}
	return item, rawToken, nil
}

// ListPersonalAccessTokens returns all non-revoked tokens belonging to ownerID
// without any token hashes or plaintext values.
func (s *Service) ListPersonalAccessTokens(ctx context.Context, ownerID string) ([]*PersonalAccessToken, error) {
	ps, err := s.patStore()
	if err != nil {
		return nil, err
	}
	items, err := ps.ListPersonalAccessTokens(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []*PersonalAccessToken{}
	}
	return items, nil
}

// RevokePersonalAccessToken marks a token owned by ownerID as revoked immediately.
func (s *Service) RevokePersonalAccessToken(ctx context.Context, ownerID, id string) error {
	ps, err := s.patStore()
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: token id is required", ErrInvalidInput)
	}
	return ps.RevokePersonalAccessToken(ctx, ownerID, id, time.Now().UTC())
}

func (s *Service) validatePersonalAccessToken(ctx context.Context, rawToken string) (*Owner, error) {
	ps, ok := s.store.(PersonalAccessTokenStore)
	if !ok {
		return nil, ErrUnauthorized
	}
	tokenHash := HashToken(rawToken)
	item, owner, err := ps.GetPersonalAccessTokenByHash(ctx, tokenHash)
	if err != nil || item == nil || owner == nil {
		return nil, ErrUnauthorized
	}
	if item.RevokedAt != nil || !owner.IsActive {
		return nil, ErrUnauthorized
	}
	now := time.Now().UTC()
	if item.ExpiresAt != nil && now.After(*item.ExpiresAt) {
		return nil, ErrUnauthorized
	}
	// Update last_used_at best-effort without adding noise when used rapidly.
	if item.LastUsedAt == nil || now.Sub(*item.LastUsedAt) >= time.Minute {
		_ = ps.TouchPersonalAccessToken(ctx, item.ID, now)
	}
	return owner, nil
}

// DBStore implementation

func (s *DBStore) CreatePersonalAccessToken(ctx context.Context, token *PersonalAccessToken) error {
	const query = `
		INSERT INTO personal_access_tokens (id, owner_id, name, token_prefix, token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	_, err := s.db.ExecContext(ctx, query,
		token.ID, token.OwnerID, token.Name, token.TokenPrefix, token.TokenHash, token.ExpiresAt, token.CreatedAt,
	)
	return err
}

func (s *DBStore) GetPersonalAccessTokenByHash(ctx context.Context, tokenHash string) (*PersonalAccessToken, *Owner, error) {
	const query = `
		SELECT
			t.id, t.owner_id, t.name, t.token_prefix, t.token_hash, t.last_used_at, t.expires_at, t.created_at, t.revoked_at,
			o.id, o.email, o.username, o.password_hash, o.is_setup, o.name, o.role, o.is_active, o.created_at, o.updated_at
		FROM personal_access_tokens t
		JOIN owners o ON o.id = t.owner_id
		WHERE t.token_hash = $1
	`
	var item PersonalAccessToken
	var owner Owner
	var lastUsed, expires, revoked sql.NullTime
	var ownerName, ownerUsername sql.NullString
	err := s.db.QueryRowContext(ctx, query, tokenHash).Scan(
		&item.ID, &item.OwnerID, &item.Name, &item.TokenPrefix, &item.TokenHash, &lastUsed, &expires, &item.CreatedAt, &revoked,
		&owner.ID, &owner.Email, &ownerUsername, &owner.PasswordHash, &owner.IsSetup, &ownerName, &owner.Role, &owner.IsActive, &owner.CreatedAt, &owner.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrPersonalAccessTokenNotFound
		}
		return nil, nil, err
	}
	if lastUsed.Valid {
		v := lastUsed.Time
		item.LastUsedAt = &v
	}
	if expires.Valid {
		v := expires.Time
		item.ExpiresAt = &v
	}
	if revoked.Valid {
		v := revoked.Time
		item.RevokedAt = &v
	}
	if ownerName.Valid {
		owner.Name = ownerName.String
	}
	if ownerUsername.Valid {
		owner.Username = ownerUsername.String
	}
	return &item, &owner, nil
}

func (s *DBStore) ListPersonalAccessTokens(ctx context.Context, ownerID string) ([]*PersonalAccessToken, error) {
	const query = `
		SELECT id, owner_id, name, token_prefix, last_used_at, expires_at, created_at, revoked_at
		FROM personal_access_tokens
		WHERE owner_id = $1 AND revoked_at IS NULL
		ORDER BY created_at DESC
	`
	rows, err := s.db.QueryContext(ctx, query, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*PersonalAccessToken
	for rows.Next() {
		var item PersonalAccessToken
		var lastUsed, expires, revoked sql.NullTime
		if err := rows.Scan(&item.ID, &item.OwnerID, &item.Name, &item.TokenPrefix, &lastUsed, &expires, &item.CreatedAt, &revoked); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			v := lastUsed.Time
			item.LastUsedAt = &v
		}
		if expires.Valid {
			v := expires.Time
			item.ExpiresAt = &v
		}
		if revoked.Valid {
			v := revoked.Time
			item.RevokedAt = &v
		}
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (s *DBStore) RevokePersonalAccessToken(ctx context.Context, ownerID, id string, revokedAt time.Time) error {
	const query = `
		UPDATE personal_access_tokens
		SET revoked_at = $3
		WHERE id = $1 AND owner_id = $2 AND revoked_at IS NULL
	`
	res, err := s.db.ExecContext(ctx, query, id, ownerID, revokedAt)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return ErrPersonalAccessTokenNotFound
	}
	return nil
}

func (s *DBStore) TouchPersonalAccessToken(ctx context.Context, id string, usedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE personal_access_tokens SET last_used_at = $2 WHERE id = $1`, id, usedAt)
	return err
}

// MemoryStore implementation

func (s *MemoryStore) CreatePersonalAccessToken(ctx context.Context, token *PersonalAccessToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.personalAccessTokens == nil {
		s.personalAccessTokens = make(map[string]*PersonalAccessToken)
	}
	cp := *token
	s.personalAccessTokens[cp.TokenHash] = &cp
	return nil
}

func (s *MemoryStore) GetPersonalAccessTokenByHash(ctx context.Context, tokenHash string) (*PersonalAccessToken, *Owner, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.personalAccessTokens[tokenHash]
	if !ok || item == nil {
		return nil, nil, ErrPersonalAccessTokenNotFound
	}
	owner, ok := s.owners[item.OwnerID]
	if !ok && s.owner != nil && s.owner.ID == item.OwnerID {
		owner = s.owner
	}
	if owner == nil {
		return nil, nil, ErrOwnerNotFound
	}
	itemCopy := *item
	ownerCopy := *owner
	return &itemCopy, &ownerCopy, nil
}

func (s *MemoryStore) ListPersonalAccessTokens(ctx context.Context, ownerID string) ([]*PersonalAccessToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*PersonalAccessToken
	for _, item := range s.personalAccessTokens {
		if item == nil || item.OwnerID != ownerID || item.RevokedAt != nil {
			continue
		}
		cp := *item
		cp.TokenHash = ""
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (s *MemoryStore) RevokePersonalAccessToken(ctx context.Context, ownerID, id string, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.personalAccessTokens {
		if item != nil && item.ID == id && item.OwnerID == ownerID && item.RevokedAt == nil {
			ts := revokedAt
			item.RevokedAt = &ts
			return nil
		}
	}
	return ErrPersonalAccessTokenNotFound
}

func (s *MemoryStore) TouchPersonalAccessToken(ctx context.Context, id string, usedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.personalAccessTokens {
		if item != nil && item.ID == id {
			ts := usedAt
			item.LastUsedAt = &ts
			return nil
		}
	}
	return nil
}
