package client

import (
	"context"
	"net/http"
)

// Account is the workspace of the API key, with its plan and limits.
type Account struct {
	User struct {
		Role string `json:"role"`
	} `json:"user"`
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

// SeesEverything is false for a user who has access to some connections only.
func (a *Account) SeesEverything() bool { return a.User.Role != roleClientAdmin }

// Owner is the account of the API key. It does not change while the provider
// runs, so it is read once.
func (c *Client) Owner(ctx context.Context) (*Account, error) {
	c.accountLock.Lock()
	defer c.accountLock.Unlock()
	if c.account == nil {
		account, err := c.GetAccount(ctx)
		if err != nil {
			return nil, err
		}
		c.account = account
	}
	return c.account, nil
}

// GetAccount reads the account of the API key.
func (c *Client) GetAccount(ctx context.Context) (*Account, error) {
	var out Account
	if err := c.do(ctx, http.MethodGet, "/account", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
