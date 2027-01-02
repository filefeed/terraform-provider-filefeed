package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Connection is one SFTP login or email inbox of the workspace.
type Connection struct {
	ID            string     `json:"id"`
	Type          string     `json:"type"`
	Name          string     `json:"name"`
	UseHostedSFTP bool       `json:"useHostedSFTP"`
	Username      *string    `json:"awsUserName"`
	PublicKeys    *string    `json:"awsPublicKey"`
	IPAllowlist   StringList `json:"ipWhitelist"`
	CreatedAt     string     `json:"createdAt"`
	Server        *struct {
		Host *string `json:"host"`
		Port *int64  `json:"port"`
	} `json:"sftpServer"`
}

// IsHostedSFTP is true for a login on the SFTP server of FileFeed.
func (c *Connection) IsHostedSFTP() bool {
	return c.Type == "SFTP" && c.UseHostedSFTP
}

// StringList reads a list that the API sends as a JSON array, as a string that
// holds a JSON array, or as null. All three are in use for `ipWhitelist`.
type StringList []string

// UnmarshalJSON implements json.Unmarshaler.
func (l *StringList) UnmarshalJSON(raw []byte) error {
	var text *string
	if json.Unmarshal(raw, &text) == nil {
		if text == nil || *text == "" {
			*l = nil
			return nil
		}
		raw = []byte(*text)
	}
	var items []string
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("expected a list of strings: %w", err)
	}
	*l = items
	return nil
}

// ConnectionCreate is the body that creates a hosted SFTP login.
type ConnectionCreate struct {
	Name          string   `json:"name"`
	UseHostedSFTP bool     `json:"useHostedSFTP"`
	Password      string   `json:"awsPassword,omitempty"`
	PublicKeys    string   `json:"awsPublicKey,omitempty"`
	IPAllowlist   []string `json:"ipWhitelist,omitempty"`
}

// ConnectionUpdate changes only the fields that are set. A field that is set to
// JSON null is removed.
type ConnectionUpdate struct {
	Name        *string          `json:"name,omitempty"`
	Password    *string          `json:"awsPassword,omitempty"`
	PublicKeys  *json.RawMessage `json:"awsPublicKey,omitempty"`
	IPAllowlist *json.RawMessage `json:"ipWhitelist,omitempty"`
}

// JSONValue is a helper for the fields of an update that can also be null.
func JSONValue(value any) *json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		// Only strings, numbers, lists of strings and nil come here.
		panic(err)
	}
	message := json.RawMessage(raw)
	return &message
}

// CreateConnection creates a hosted SFTP login.
func (c *Client) CreateConnection(ctx context.Context, body ConnectionCreate) (*Connection, error) {
	body.UseHostedSFTP = true
	var out Connection
	if err := c.do(ctx, http.MethodPost, "/connections", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetConnection reads one connection.
func (c *Client) GetConnection(ctx context.Context, id string) (*Connection, error) {
	path, err := pathWithID("/connections", id)
	if err != nil {
		return nil, err
	}
	var out Connection
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListConnections reads every connection of the workspace.
func (c *Client) ListConnections(ctx context.Context) ([]Connection, error) {
	var out []Connection
	if err := c.do(ctx, http.MethodGet, "/connections", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateConnection changes a connection.
func (c *Client) UpdateConnection(ctx context.Context, id string, body ConnectionUpdate) (*Connection, error) {
	path, err := pathWithID("/connections", id)
	if err != nil {
		return nil, err
	}
	var out Connection
	if err := c.do(ctx, http.MethodPatch, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteConnection deletes a connection and its SFTP login.
func (c *Client) DeleteConnection(ctx context.Context, id string) error {
	path, err := pathWithID("/connections", id)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}
