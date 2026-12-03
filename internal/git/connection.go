package git

import (
	"encoding/json"
	"errors"
	"github.com/buchin/cuan/internal/crypto"
	"os"
	"path/filepath"
)

// Connection is persisted privately; Token is never serialized in plaintext.
type Connection struct {
	Account        Account  `json:"account"`
	EncryptedToken string   `json:"encrypted_token"`
	Scopes         []string `json:"scopes,omitempty"`
}

func SaveConnection(path, secret, token string, account Account) error {
	return SaveConnectionWithScopes(path, secret, token, account, nil)
}

// SaveConnectionWithScopes also records the token's OAuth scopes so issue
// readiness can be reported without exposing the credential. Fine-grained
// tokens report no scopes; their access is confirmed by the actual request.
func SaveConnectionWithScopes(path, secret, token string, account Account, scopes []string) error {
	if token == "" || account.Login == "" {
		return errors.New("GitHub connection is incomplete")
	}
	encrypted, err := crypto.Encrypt(token, secret)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(Connection{Account: account, EncryptedToken: encrypted, Scopes: scopes})
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".github-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(raw)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	return err
}
func LoadConnection(path, secret string) (Account, string, error) {
	account, token, _, err := LoadConnectionWithScopes(path, secret)
	return account, token, err
}

// LoadConnectionWithScopes returns the saved account, decrypted token and the
// OAuth scopes GitHub reported when the connection was saved.
func LoadConnectionWithScopes(path, secret string) (Account, string, []string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Account{}, "", nil, err
	}
	var saved Connection
	if json.Unmarshal(raw, &saved) != nil || saved.Account.Login == "" || saved.EncryptedToken == "" {
		return Account{}, "", nil, errors.New("Saved GitHub connection is invalid")
	}
	token, err := crypto.Decrypt(saved.EncryptedToken, secret)
	if err != nil {
		return Account{}, "", nil, errors.New("Saved GitHub access could not be read")
	}
	return saved.Account, token, saved.Scopes, nil
}
