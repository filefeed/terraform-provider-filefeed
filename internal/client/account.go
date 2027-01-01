package client

import (
	"context"
	"net/http"
)

// Account is the workspace of the API key, with its plan and limits.
type Account struct {
	Workspace struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Subdomain string `json:"subdomain"`
	} `json:"workspace"`
	Plan struct {
		Name   string  `json:"name"`
		Status *string `json:"status"`
		Limits struct {
			Connections  *int64 `json:"connections"`
			StorageBytes *int64 `json:"storageBytes"`
			Pipelines    *int64 `json:"pipelines"`
			Schemas      *int64 `json:"schemas"`
			Webhooks     *int64 `json:"webhooks"`
			MonthlyRuns  *int64 `json:"monthlyRuns"`
		} `json:"limits"`
	} `json:"plan"`
	Usage struct {
		Connections  *int64 `json:"connections"`
		StorageBytes *int64 `json:"storageBytes"`
		Webhooks     *int64 `json:"webhooks"`
	} `json:"usage"`
	LimitsEnforced bool `json:"limitsEnforced"`
	Features       struct {
		ShareLinks  bool `json:"shareLinks"`
		ActivityLog bool `json:"activityLog"`
		Forwarding  bool `json:"forwarding"`
		SSHKeys     bool `json:"sshKeys"`
	} `json:"features"`
}

// GetAccount reads the account of the API key.
func (c *Client) GetAccount(ctx context.Context) (*Account, error) {
	var out Account
	if err := c.do(ctx, http.MethodGet, "/account", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
