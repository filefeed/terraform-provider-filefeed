package client

import (
	"context"
	"net/http"
)

// Webhook is an endpoint that FileFeed calls.
type Webhook struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description *string           `json:"description"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	IsActive    bool              `json:"isActive"`
	CreatedAt   string            `json:"createdAt"`
	// Secret is in the answer of a create only. GetWebhookSecret reads it later.
	Secret string `json:"secret"`
}

// WebhookBody creates or changes a webhook. Every field is always sent: the API
// wants the headers again when the URL changes, and a full body also removes a
// header that is no longer in the configuration.
type WebhookBody struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	IsActive    bool              `json:"isActive"`
}

// CreateWebhook creates a webhook.
func (c *Client) CreateWebhook(ctx context.Context, body WebhookBody) (*Webhook, error) {
	var out Webhook
	if err := c.do(ctx, http.MethodPost, "/webhooks", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetWebhook reads one webhook.
func (c *Client) GetWebhook(ctx context.Context, id string) (*Webhook, error) {
	path, err := pathWithID("/webhooks", id)
	if err != nil {
		return nil, err
	}
	var out Webhook
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetWebhookSecret reads the signing secret of a webhook.
func (c *Client) GetWebhookSecret(ctx context.Context, id string) (string, error) {
	path, err := pathWithID("/webhooks", id)
	if err != nil {
		return "", err
	}
	var out struct {
		Secret string `json:"secret"`
	}
	if err := c.do(ctx, http.MethodGet, path+"/secret", nil, &out); err != nil {
		return "", err
	}
	return out.Secret, nil
}

// UpdateWebhook changes a webhook.
func (c *Client) UpdateWebhook(ctx context.Context, id string, body WebhookBody) (*Webhook, error) {
	path, err := pathWithID("/webhooks", id)
	if err != nil {
		return nil, err
	}
	var out Webhook
	if err := c.do(ctx, http.MethodPatch, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteWebhook deletes a webhook.
func (c *Client) DeleteWebhook(ctx context.Context, id string) error {
	path, err := pathWithID("/webhooks", id)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// UploadSubscription says that a webhook is called for uploads of one
// connection, or of every connection when ConnectionID is nil.
type UploadSubscription struct {
	ID           string  `json:"id"`
	WebhookID    string  `json:"webhookId"`
	ConnectionID *string `json:"connectionId"`
	CreatedAt    string  `json:"createdAt"`
}

// CreateUploadSubscription subscribes a webhook to uploads.
func (c *Client) CreateUploadSubscription(ctx context.Context, webhookID string, connectionID *string) (*UploadSubscription, error) {
	body := struct {
		WebhookID    string  `json:"webhookId"`
		ConnectionID *string `json:"connectionId,omitempty"`
	}{webhookID, connectionID}
	var out UploadSubscription
	if err := c.do(ctx, http.MethodPost, "/storage-events/subscriptions", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetUploadSubscription finds a subscription in the list: the API has no route
// for one. It answers as the other reads do, with a 404, when the list does not
// hold it.
func (c *Client) GetUploadSubscription(ctx context.Context, id string) (*UploadSubscription, error) {
	var out []UploadSubscription
	if err := c.do(ctx, http.MethodGet, "/storage-events/subscriptions", nil, &out); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].ID == id {
			return &out[i], nil
		}
	}
	return nil, &Error{Status: http.StatusNotFound, Method: http.MethodGet, Path: "/storage-events/subscriptions",
		Message: "the workspace has no subscription " + id}
}

// DeleteUploadSubscription removes a subscription.
func (c *Client) DeleteUploadSubscription(ctx context.Context, id string) error {
	path, err := pathWithID("/storage-events/subscriptions", id)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}
