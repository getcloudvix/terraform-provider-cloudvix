package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// Snapshot is a snapshot of one server.
type Snapshot struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Status      string  `json:"status"` // creating, available, failed, deleting
	CreatedAt   string  `json:"created_at"`
	AvailableAt *string `json:"available_at"`
}

func snapPath(serverID, snapshotID string) string {
	p := "/servers/" + url.PathEscape(serverID) + "/snapshots"
	if snapshotID != "" {
		p += "/" + url.PathEscape(snapshotID)
	}
	return p
}

// CreateSnapshot takes a snapshot. The same idempotencyKey answers with the same snapshot.
func (c *Client) CreateSnapshot(ctx context.Context, serverID string, name *string, idempotencyKey string) (*Snapshot, error) {
	body := map[string]string{}
	if name != nil {
		body["name"] = *name
	}
	b, _ := json.Marshal(body)
	var out Snapshot
	if _, err := c.doStatus(ctx, http.MethodPost, snapPath(serverID, ""), strings.NewReader(string(b)), map[string]string{"Idempotency-Key": idempotencyKey}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSnapshot reads one snapshot; a missing one is a 404 APIError (see IsNotFound).
func (c *Client) GetSnapshot(ctx context.Context, serverID, snapshotID string) (*Snapshot, error) {
	var out Snapshot
	if err := c.Do(ctx, http.MethodGet, snapPath(serverID, snapshotID), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSnapshot removes a snapshot (needs a key with the snapshot-delete permission). Already gone is not an error.
func (c *Client) DeleteSnapshot(ctx context.Context, serverID, snapshotID string) error {
	err := c.Do(ctx, http.MethodDelete, snapPath(serverID, snapshotID), nil, nil, nil)
	if err != nil && IsNotFound(err) {
		return nil
	}
	return err
}
