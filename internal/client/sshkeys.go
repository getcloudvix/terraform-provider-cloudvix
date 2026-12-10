package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// SSHKey is a public SSH key of the account.
type SSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	CreatedAt   string `json:"created_at"`
}

// GetSSHKey reads one key; a missing key is an APIError with status 404 (see IsNotFound).
func (c *Client) GetSSHKey(ctx context.Context, id string) (*SSHKey, error) {
	var out SSHKey
	if err := c.Do(ctx, http.MethodGet, "/ssh-keys/"+url.PathEscape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSSHKeys returns all keys of the account.
func (c *Client) ListSSHKeys(ctx context.Context) ([]SSHKey, error) {
	var out struct {
		Keys []SSHKey `json:"ssh_keys"`
	}
	if err := c.Do(ctx, http.MethodGet, "/ssh-keys", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Keys, nil
}

// CreateSSHKey adds a key. The API is idempotent by content: a key that is already in the account
// answers 200 with the stored key (created is then false), so a repeat adds nothing.
func (c *Client) CreateSSHKey(ctx context.Context, name, publicKey string) (key *SSHKey, created bool, err error) {
	body, _ := json.Marshal(map[string]string{"name": name, "public_key": publicKey})
	var out SSHKey
	status, err := c.doStatus(ctx, http.MethodPost, "/ssh-keys", strings.NewReader(string(body)), nil, &out)
	if err != nil {
		return nil, false, err
	}
	return &out, status == http.StatusCreated, nil
}

// DeleteSSHKey removes a key. A key that is already gone is not an error.
func (c *Client) DeleteSSHKey(ctx context.Context, id string) error {
	err := c.Do(ctx, http.MethodDelete, "/ssh-keys/"+url.PathEscape(id), nil, nil, nil)
	if err != nil && IsNotFound(err) {
		return nil
	}
	return err
}
