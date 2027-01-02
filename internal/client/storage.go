package client

import (
	"context"
	"encoding/json"
	"net/http"
)

// Values of ShareLink.Type and ShareLink.Status that the provider reads.
const (
	LinkTypeShare     = "SHARE"
	LinkTypeUpload    = "UPLOAD"
	LinkStatusRevoked = "revoked"
)

// ShareLink is a public link to a file or folder, or a link to upload files.
type ShareLink struct {
	ID               string  `json:"id"`
	Type             string  `json:"type"`
	ConnectionID     string  `json:"connectionId"`
	Path             string  `json:"path"`
	Name             *string `json:"name"`
	URL              *string `json:"url"`
	ExpiresAt        *string `json:"expiresAt"`
	HasPassword      bool    `json:"hasPassword"`
	MaxUses          *int64  `json:"maxUses"`
	MaxFileSizeBytes *int64  `json:"maxFileSizeBytes"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"createdAt"`
}

// ShareLinkCreate is the body that creates a link. The field `expiresAt` is
// left out for the default of the API (30 days) and null for no end.
type ShareLinkCreate struct {
	ConnectionID     string           `json:"connectionId"`
	Type             string           `json:"type"`
	Path             string           `json:"path"`
	Name             *string          `json:"name,omitempty"`
	Password         *string          `json:"password,omitempty"`
	ExpiresAt        *json.RawMessage `json:"expiresAt,omitempty"`
	MaxUses          *int64           `json:"maxUses,omitempty"`
	MaxFileSizeBytes *int64           `json:"maxFileSizeBytes,omitempty"`
}

// CreateShareLink creates a link. The answer holds the URL, and no later one does.
func (c *Client) CreateShareLink(ctx context.Context, body ShareLinkCreate) (*ShareLink, error) {
	var out ShareLink
	if err := c.do(ctx, http.MethodPost, "/storage-links", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ShareLinkUpdate is the body that changes a link. A nil field is left out and
// does not change, and a JSON null clears it: no end, no password, no limit.
type ShareLinkUpdate struct {
	ExpiresAt *json.RawMessage `json:"expiresAt,omitempty"`
	Password  *json.RawMessage `json:"password,omitempty"`
	MaxUses   *json.RawMessage `json:"maxUses,omitempty"`
}

// UpdateShareLink changes a link. Its address stays the same, and the answer
// does not hold it. The API refuses a body with no field.
func (c *Client) UpdateShareLink(ctx context.Context, id string, body ShareLinkUpdate) (*ShareLink, error) {
	path, err := pathWithID("/storage-links", id)
	if err != nil {
		return nil, err
	}
	var out ShareLink
	if err := c.do(ctx, http.MethodPatch, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetShareLink reads one link. A revoked link is still found.
func (c *Client) GetShareLink(ctx context.Context, id string) (*ShareLink, error) {
	path, err := pathWithID("/storage-links", id)
	if err != nil {
		return nil, err
	}
	var out ShareLink
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeShareLink ends a link.
func (c *Client) RevokeShareLink(ctx context.Context, id string) error {
	path, err := pathWithID("/storage-links", id)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// Values of ForwardingRule.DestinationType.
const (
	DestinationS3   = "S3"
	DestinationSFTP = "SFTP"
)

// ForwardingRule copies each new file of a connection to a server of the customer.
type ForwardingRule struct {
	ID                     string  `json:"id"`
	Name                   string  `json:"name"`
	ConnectionID           string  `json:"connectionId"`
	Enabled                bool    `json:"enabled"`
	PathPrefix             *string `json:"pathPrefix"`
	IncludePipelineFolders bool    `json:"includePipelineFolders"`
	DestinationType        string  `json:"destinationType"`
	S3                     *struct {
		Bucket      string `json:"bucket"`
		Region      string `json:"region"`
		Prefix      string `json:"prefix"`
		AccessKeyID string `json:"accessKeyId"`
	} `json:"s3"`
	SFTP *struct {
		Host      string `json:"host"`
		Port      int64  `json:"port"`
		Username  string `json:"username"`
		RemoteDir string `json:"remoteDir"`
	} `json:"sftp"`
	CreatedAt string `json:"createdAt"`
}

// S3Destination is an S3 bucket. An empty secret keeps the stored one.
type S3Destination struct {
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	Prefix          string `json:"prefix"`
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey,omitempty"`
}

// SFTPDestination is an SFTP server. Empty secrets keep the stored ones.
type SFTPDestination struct {
	Host       string `json:"host"`
	Port       int64  `json:"port"`
	Username   string `json:"username"`
	RemoteDir  string `json:"remoteDir"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

// ForwardingRuleBody creates or changes a rule. ConnectionID is sent on create
// only: a rule cannot move to another connection.
type ForwardingRuleBody struct {
	Name                   string           `json:"name"`
	ConnectionID           string           `json:"connectionId,omitempty"`
	Enabled                bool             `json:"enabled"`
	PathPrefix             *string          `json:"pathPrefix"`
	IncludePipelineFolders bool             `json:"includePipelineFolders"`
	DestinationType        string           `json:"destinationType"`
	S3                     *S3Destination   `json:"s3,omitempty"`
	SFTP                   *SFTPDestination `json:"sftp,omitempty"`
}

// CreateForwardingRule creates a rule.
func (c *Client) CreateForwardingRule(ctx context.Context, body ForwardingRuleBody) (*ForwardingRule, error) {
	var out ForwardingRule
	if err := c.do(ctx, http.MethodPost, "/storage-forwarding/rules", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetForwardingRule reads one rule.
func (c *Client) GetForwardingRule(ctx context.Context, id string) (*ForwardingRule, error) {
	path, err := pathWithID("/storage-forwarding/rules", id)
	if err != nil {
		return nil, err
	}
	var out ForwardingRule
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateForwardingRule changes a rule.
func (c *Client) UpdateForwardingRule(ctx context.Context, id string, body ForwardingRuleBody) (*ForwardingRule, error) {
	path, err := pathWithID("/storage-forwarding/rules", id)
	if err != nil {
		return nil, err
	}
	body.ConnectionID = ""
	var out ForwardingRule
	if err := c.do(ctx, http.MethodPatch, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteForwardingRule deletes a rule and its delivery history.
func (c *Client) DeleteForwardingRule(ctx context.Context, id string) error {
	path, err := pathWithID("/storage-forwarding/rules", id)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// Feature is a part of the API that can be off for a workspace.
type Feature string

// The features that the resources of this provider use.
const (
	FeatureShareLinks   Feature = "storage-links"
	FeatureUploadEvents Feature = "storage-events"
	FeatureForwarding   Feature = "storage-forwarding"
)

// FeatureEnabled asks whether a feature is on for the workspace. While one is
// off, its other routes answer 404, as if nothing was there.
func (c *Client) FeatureEnabled(ctx context.Context, feature Feature) (bool, error) {
	var out struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.do(ctx, http.MethodGet, "/"+string(feature)+"/enabled", nil, &out); err != nil {
		return false, err
	}
	return out.Enabled, nil
}
