// Package standin is a small copy of the FileFeed API in memory, for the tests
// of the provider. It answers with the shapes that the real API was seen to
// send, including the odd ones: `ipWhitelist` is a string that holds JSON, a
// link that was ended is still found, and an attribute is cleaned up on the way in.
//
// The acceptance tests also run against a real backend. See CONTRIBUTING.md.
package standin

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The keys that the stand-in accepts.
const (
	// APIKey is the key of an admin of the workspace that holds everything.
	APIKey = "stand-in-key"
	// OtherAPIKey is the key of an admin of another workspace, which is empty.
	OtherAPIKey = "stand-in-other-workspace-key"
	// ScopedAPIKey is the key of a user of the first workspace who may see some
	// connections only, and none of the ones in the stand-in.
	ScopedAPIKey = "stand-in-scoped-key"
)

// Request is one call that the stand-in got.
type Request struct {
	Method string
	Path   string
	Body   map[string]any
	Header http.Header
}

// Server is the stand-in. Change its fields only through Set.
type Server struct {
	URL string

	mu       sync.Mutex
	server   *httptest.Server
	requests []Request
	nextID   int
	failures []failure

	connections   map[string]map[string]any
	passwords     map[string]bool
	webhooks      map[string]map[string]any
	secrets       map[string]string
	subscriptions map[string]map[string]any
	links         map[string]map[string]any
	rules         map[string]map[string]any

	// Off holds the features that are off for the workspace.
	off map[string]bool
}

type failure struct {
	method, pathPrefix string
	status             int
	header             map[string]string
	body               string
	// after is true when the API does the work before the answer is lost.
	after bool
}

// New starts a stand-in. Close it after use.
func New() *Server {
	s := &Server{
		connections: map[string]map[string]any{}, passwords: map[string]bool{},
		webhooks: map[string]map[string]any{}, secrets: map[string]string{},
		subscriptions: map[string]map[string]any{}, links: map[string]map[string]any{},
		rules: map[string]map[string]any{}, off: map[string]bool{},
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.server.URL
	return s
}

// Close stops the stand-in.
func (s *Server) Close() { s.server.Close() }

// Requests gives the calls so far that match, oldest first.
func (s *Server) Requests(method, pathPrefix string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Request
	for _, r := range s.requests {
		if r.Method == method && strings.HasPrefix(r.Path, pathPrefix) {
			out = append(out, r)
		}
	}
	return out
}

// Fail makes the next matching call fail once.
func (s *Server) Fail(method, pathPrefix string, status int, header map[string]string, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, failure{method, pathPrefix, status, header, body, false})
}

// LoseAnswer makes the next matching call do its work and then answer as a
// gateway that did not wait long enough.
func (s *Server) LoseAnswer(method, pathPrefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, failure{method, pathPrefix, http.StatusGatewayTimeout, nil, "", true})
}

// SetFeature switches a feature of the workspace, as storage-links.
func (s *Server) SetFeature(name string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.off[name] = !on
}

// Edit changes stored objects as another person in the dashboard would.
func (s *Server) Edit(kind string, edit func(id string, object map[string]any)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, object := range s.store(kind) {
		edit(id, object)
	}
}

// Forget removes every object of a kind, behind the back of Terraform.
func (s *Server) Forget(kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.store(kind))
}

// Count says how many objects of a kind there are. Ended links do not count.
func (s *Server) Count(kind string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, object := range s.store(kind) {
		if object["status"] != "revoked" {
			count++
		}
	}
	return count
}

// AddConnection puts a connection in the workspace that Terraform did not make.
func (s *Server) AddConnection(name, kind string, hosted bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id()
	connection := map[string]any{"id": id, "type": kind, "name": name, "useHostedSFTP": hosted, "createdAt": now()}
	if kind == "SFTP" {
		connection["awsUserName"] = slug(name)
		connection["awsPublicKey"] = nil
		connection["ipWhitelist"] = nil
		host := "sftp.customer.example"
		if hosted {
			host = "sftp.filefeed.test"
		}
		connection["sftpServer"] = map[string]any{"host": host, "port": 22}
	}
	s.connections[id] = connection
	return id
}

func (s *Server) store(kind string) map[string]map[string]any {
	switch kind {
	case "connections":
		return s.connections
	case "webhooks":
		return s.webhooks
	case "subscriptions":
		return s.subscriptions
	case "links":
		return s.links
	case "rules":
		return s.rules
	}
	panic("unknown kind " + kind)
}

type httpError struct {
	status  int
	message any
	code    string
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.requests = append(s.requests, Request{r.Method, r.URL.Path, body, r.Header.Clone()})

	for i, f := range s.failures {
		if f.method == r.Method && strings.HasPrefix(r.URL.Path, f.pathPrefix) {
			s.failures = slices.Delete(s.failures, i, i+1)
			if f.after {
				_, _, _ = s.route(r, body)
			}
			for name, value := range f.header {
				w.Header()[name] = []string{value}
			}
			w.WriteHeader(f.status)
			_, _ = io.WriteString(w, f.body)
			return
		}
	}

	status, answer, problem := s.route(r, body)
	w.Header().Set("Content-Type", "application/json")
	if problem != nil {
		w.WriteHeader(problem.status)
		out := map[string]any{"message": problem.message, "statusCode": problem.status}
		if problem.code != "" {
			out["code"] = problem.code
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	w.WriteHeader(status)
	if answer != nil {
		_ = json.NewEncoder(w).Encode(answer)
	}
}

func (s *Server) route(r *http.Request, body map[string]any) (int, any, *httpError) {
	key := r.Header.Get("x-api-key")
	if key != APIKey && key != OtherAPIKey && key != ScopedAPIKey {
		return 0, nil, &httpError{401, "Invalid API key", ""}
	}
	if r.Header.Get("FileFeed-Version") != "2026-05-25" {
		return 0, nil, &httpError{400, "the stand-in answers version 2026-05-25 only", ""}
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	notFound := &httpError{404, "Cannot " + r.Method + " " + r.URL.Path, ""}

	if key != APIKey && parts[0] != "account" && parts[len(parts)-1] != "enabled" {
		if r.Method == http.MethodGet && (len(parts) == 1 || key == OtherAPIKey && parts[len(parts)-1] == "subscriptions") {
			return 200, []any{}, nil
		}
		// A scoped user gets 404 where some of the objects can be theirs, and 403
		// where none can.
		reads := parts[0] == "connections" && r.Method == http.MethodGet
		if key == ScopedAPIKey && !reads && parts[0] != "storage-links" {
			return 0, nil, &httpError{403, "Your role is not permitted to perform this action.", ""}
		}
		return 0, nil, &httpError{404, "Not found", ""}
	}

	switch parts[0] {
	case "account":
		return s.account(key)
	case "connections":
		return s.connectionRoute(r.Method, parts[1:], body)
	case "webhooks":
		return s.webhookRoute(r.Method, parts[1:], body)
	case "storage-events", "storage-links", "storage-forwarding":
		if len(parts) == 2 && parts[1] == "enabled" {
			return 200, map[string]any{"enabled": !s.off[parts[0]]}, nil
		}
		if s.off[parts[0]] {
			return 0, nil, &httpError{404, "Not Found", ""}
		}
		switch {
		case parts[0] == "storage-links":
			return s.linkRoute(r.Method, parts[1:], body)
		case len(parts) > 1 && parts[1] == "subscriptions":
			return s.subscriptionRoute(r.Method, parts[2:], body)
		case len(parts) > 1 && parts[1] == "rules":
			return s.ruleRoute(r.Method, parts[2:], body)
		}
	}
	return 0, nil, notFound
}

func (s *Server) account(key string) (int, any, *httpError) {
	role, workspace := "admin", map[string]any{"id": "ws-1", "name": "Acme", "subdomain": "acme"}
	switch key {
	case OtherAPIKey:
		workspace = map[string]any{"id": "ws-2", "name": "Other", "subdomain": "other"}
	case ScopedAPIKey:
		role = "client_admin"
	}
	return 200, map[string]any{
		"user":      map[string]any{"role": role},
		"workspace": workspace,
		"plan": map[string]any{"name": "Team", "status": "active", "limits": map[string]any{
			"connections": 5, "storageBytes": 53687091200, "pipelines": 10, "schemas": 3, "webhooks": nil, "monthlyRuns": 100}},
		"usage":          map[string]any{"connections": len(s.connections), "webhooks": len(s.webhooks)},
		"limitsEnforced": false,
		"features": map[string]any{"shareLinks": !s.off["storage-links"], "activityLog": !s.off["storage-events"],
			"forwarding": !s.off["storage-forwarding"], "sshKeys": true},
	}, nil
}

func (s *Server) connectionRoute(method string, parts []string, body map[string]any) (int, any, *httpError) {
	if len(parts) == 0 {
		switch method {
		case http.MethodGet:
			return 200, values(s.connections), nil
		case http.MethodPost:
			name, _ := body["name"].(string)
			if s.nameTaken(s.connections, name, "") {
				return 0, nil, &httpError{409, "Client with name " + name + " already exists in this workspace", ""}
			}
			_, hasPassword := body["awsPassword"].(string)
			keys := cleanKeys(body["awsPublicKey"])
			if !hasPassword && keys == nil {
				return 0, nil, &httpError{400, "Either password or SSH public key must be provided for SFTP authentication", ""}
			}
			id := s.id()
			s.passwords[id] = hasPassword
			s.connections[id] = map[string]any{
				"id": id, "type": "SFTP", "name": name, "useHostedSFTP": true, "awsUserName": slug(name),
				"awsPublicKey": keys, "ipWhitelist": listInString(body["ipWhitelist"]), "createdAt": now(),
				"sftpServer": map[string]any{"host": "sftp.filefeed.test", "port": 22},
			}
			return 201, s.connections[id], nil
		}
	}
	if len(parts) != 1 || s.connections[parts[0]] == nil {
		return 0, nil, &httpError{404, "Client with ID not found", ""}
	}
	id := parts[0]
	connection := s.connections[id]
	switch method {
	case http.MethodGet:
		return 200, connection, nil
	case http.MethodPatch:
		if len(body) == 0 {
			return 0, nil, &httpError{400, "At least one of these fields must be provided", ""}
		}
		if name, sent := body["name"].(string); sent {
			if s.nameTaken(s.connections, name, id) {
				return 0, nil, &httpError{409, "Client with name " + name + " already exists in this workspace", ""}
			}
			connection["name"] = name
		}
		if _, sent := body["awsPassword"].(string); sent {
			s.passwords[id] = true
		}
		if value, sent := body["awsPublicKey"]; sent {
			keys := cleanKeys(value)
			if keys == nil && !s.passwords[id] {
				return 0, nil, &httpError{400, "This SFTP login has no password, so its last SSH public key cannot be removed", ""}
			}
			connection["awsPublicKey"] = keys
		}
		if value, sent := body["ipWhitelist"]; sent {
			connection["ipWhitelist"] = listInString(value)
		}
		return 200, connection, nil
	case http.MethodDelete:
		delete(s.connections, id)
		for _, store := range []map[string]map[string]any{s.subscriptions, s.links, s.rules} {
			for key, object := range store {
				if object["connectionId"] == id {
					delete(store, key)
				}
			}
		}
		return 200, nil, nil
	}
	return 0, nil, &httpError{404, "Not Found", ""}
}

func (s *Server) webhookRoute(method string, parts []string, body map[string]any) (int, any, *httpError) {
	if len(parts) == 0 && method == http.MethodPost {
		name, _ := body["name"].(string)
		if s.nameTaken(s.webhooks, name, "") {
			return 0, nil, &httpError{409, "Webhook with name " + name + " already exists in this workspace", ""}
		}
		id := s.id()
		webhook := map[string]any{"id": id, "createdAt": now(), "eventType": "GENERAL"}
		copyFields(webhook, body, "name", "description", "url", "headers", "isActive")
		s.webhooks[id] = webhook
		s.secrets[id] = "secret-of-" + id
		answer := map[string]any{"secret": s.secrets[id]}
		for key, value := range webhook {
			answer[key] = value
		}
		return 201, answer, nil
	}
	if len(parts) == 0 || s.webhooks[parts[0]] == nil {
		return 0, nil, &httpError{404, "Webhook not found", ""}
	}
	id := parts[0]
	webhook := s.webhooks[id]
	switch {
	case len(parts) == 2 && parts[1] == "secret" && method == http.MethodGet:
		return 200, map[string]any{"secret": s.secrets[id]}, nil
	case method == http.MethodGet:
		return 200, webhook, nil
	case method == http.MethodPatch:
		stored, _ := webhook["headers"].(map[string]any)
		if _, sent := body["headers"]; !sent && len(stored) > 0 && body["url"] != webhook["url"] {
			return 0, nil, &httpError{400, "This webhook sends extra headers, and the stored ones are not sent to a new URL.", "SECRET_REQUIRED"}
		}
		copyFields(webhook, body, "name", "description", "url", "headers", "isActive")
		return 200, webhook, nil
	case method == http.MethodDelete:
		delete(s.webhooks, id)
		for key, subscription := range s.subscriptions {
			if subscription["webhookId"] == id {
				delete(s.subscriptions, key)
			}
		}
		return 200, nil, nil
	}
	return 0, nil, &httpError{404, "Not Found", ""}
}

func (s *Server) subscriptionRoute(method string, parts []string, body map[string]any) (int, any, *httpError) {
	switch {
	case len(parts) == 0 && method == http.MethodGet:
		return 200, values(s.subscriptions), nil
	case len(parts) == 0 && method == http.MethodPost:
		webhookID, _ := body["webhookId"].(string)
		if s.webhooks[webhookID] == nil {
			return 0, nil, &httpError{404, "Webhook not found", ""}
		}
		for _, other := range s.subscriptions {
			if other["webhookId"] == webhookID && other["connectionId"] == body["connectionId"] {
				return 0, nil, &httpError{409, "This webhook is already subscribed to these uploads", ""}
			}
		}
		id := s.id()
		s.subscriptions[id] = map[string]any{"id": id, "webhookId": webhookID, "connectionId": body["connectionId"], "createdAt": now()}
		return 201, s.subscriptions[id], nil
	case len(parts) == 1 && method == http.MethodDelete && s.subscriptions[parts[0]] != nil:
		delete(s.subscriptions, parts[0])
		return 204, nil, nil
	}
	return 0, nil, &httpError{404, "Subscription not found", ""}
}

func (s *Server) linkRoute(method string, parts []string, body map[string]any) (int, any, *httpError) {
	if len(parts) == 0 && method == http.MethodPost {
		connectionID, _ := body["connectionId"].(string)
		if s.connections[connectionID] == nil {
			return 0, nil, &httpError{404, "Connection not found", ""}
		}
		id := s.id()
		password, _ := body["password"].(string)
		link := map[string]any{"id": id, "createdAt": now(), "status": "active", "url": nil, "maxFileSizeBytes": nil,
			"useCount": 0, "hasPassword": password != ""}
		copyFields(link, body, "connectionId", "type", "path", "name", "maxUses", "maxFileSizeBytes")
		if link["type"] == "UPLOAD" && link["maxFileSizeBytes"] == nil {
			link["maxFileSizeBytes"] = 1 << 30
		}
		link["expiresAt"] = time.Now().UTC().Add(30 * 24 * time.Hour).Format(timeFormat)
		if problem := applyEnd(link, body); problem != nil {
			return 0, nil, problem
		}
		s.links[id] = link
		answer := map[string]any{}
		for key, value := range link {
			answer[key] = value
		}
		answer["url"] = "https://acme.filefeed.test/l/token-" + id
		return 201, answer, nil
	}
	if len(parts) != 1 || s.links[parts[0]] == nil {
		return 0, nil, &httpError{404, "Link not found", ""}
	}
	link := s.links[parts[0]]
	switch method {
	case http.MethodGet:
		return 200, withStatus(link), nil
	case http.MethodPatch:
		if problem := changeLink(link, body); problem != nil {
			return 0, nil, problem
		}
		return 200, withStatus(link), nil
	case http.MethodDelete:
		link["status"] = "revoked"
		return 204, nil, nil
	}
	return 0, nil, &httpError{404, "Not Found", ""}
}

// changeLink changes a link as the API does. A field that is left out stays, and
// null clears it. Nothing is written when one of the fields is refused.
func changeLink(link, body map[string]any) *httpError {
	for name := range body {
		if name != "expiresAt" && name != "password" && name != "maxUses" {
			return &httpError{400, []string{"property " + name + " should not exist"}, ""}
		}
	}
	if link["status"] == "revoked" {
		return &httpError{409, "This link is revoked and can not be changed. Create a new one", ""}
	}
	password, sendsPassword := body["password"]
	if text, isText := password.(string); isText && utf8.RuneCountInString(text) < 8 {
		return &httpError{400, []string{"password must be longer than or equal to 8 characters"}, ""}
	}
	limit, sendsLimit := body["maxUses"]
	if limit != nil && number(limit) < number(link["useCount"]) {
		return &httpError{400, fmt.Sprintf("maxUses can not be below the %v uses this link already has", link["useCount"]), ""}
	}
	if len(body) == 0 {
		return &httpError{400, "Send at least one of expiresAt, password and maxUses", ""}
	}
	if problem := applyEnd(link, body); problem != nil {
		return problem
	}
	if sendsLimit {
		link["maxUses"] = limit
	}
	if sendsPassword {
		link["hasPassword"] = password != nil
		if link["status"] == "locked" {
			link["status"] = "active"
		}
	}
	return nil
}

func applyEnd(link, body map[string]any) *httpError {
	value, sent := body["expiresAt"]
	if !sent {
		return nil
	}
	text, isText := value.(string)
	if !isText {
		link["expiresAt"] = nil
		return nil
	}
	end, err := time.Parse(time.RFC3339, text)
	switch {
	case err != nil:
		return &httpError{400, []string{"expiresAt must be a valid ISO 8601 date string"}, ""}
	case !end.After(time.Now()):
		return &httpError{400, "expiresAt must be in the future", ""}
	case end.After(time.Now().Add(365 * 24 * time.Hour)):
		return &httpError{400, "expiresAt can be at most 365 days ahead", ""}
	}
	link["expiresAt"] = end.UTC().Format(timeFormat)
	return nil
}

// withStatus is a link as the API answers it. The status follows from the end and
// the uses, except for a link that was ended or locked.
func withStatus(link map[string]any) map[string]any {
	out := maps.Clone(link)
	if out["status"] == "revoked" {
		return out
	}
	if text, _ := out["expiresAt"].(string); text != "" {
		if end, err := time.Parse(time.RFC3339, text); err == nil && !end.After(time.Now()) {
			out["status"] = "expired"
			return out
		}
	}
	if out["status"] != "locked" && out["maxUses"] != nil && number(out["useCount"]) >= number(out["maxUses"]) {
		out["status"] = "exhausted"
	}
	return out
}

// number reads a number from a JSON body or from the code of a test.
func number(value any) float64 {
	switch value := value.(type) {
	case int:
		return float64(value)
	case float64:
		return value
	}
	return 0
}

func (s *Server) ruleRoute(method string, parts []string, body map[string]any) (int, any, *httpError) {
	if len(parts) == 0 && method == http.MethodPost {
		connectionID, _ := body["connectionId"].(string)
		if s.connections[connectionID] == nil {
			return 0, nil, &httpError{404, "Connection not found", ""}
		}
		id := s.id()
		rule := map[string]any{"id": id, "createdAt": now(), "connectionId": connectionID}
		if problem := applyRule(rule, body); problem != nil {
			return 0, nil, problem
		}
		s.rules[id] = rule
		return 201, rule, nil
	}
	if len(parts) != 1 || s.rules[parts[0]] == nil {
		return 0, nil, &httpError{404, "Forwarding rule not found", ""}
	}
	switch method {
	case http.MethodGet:
		return 200, s.rules[parts[0]], nil
	case http.MethodPatch:
		if _, sent := body["connectionId"]; sent {
			return 0, nil, &httpError{400, []string{"property connectionId should not exist"}, ""}
		}
		if problem := applyRule(s.rules[parts[0]], body); problem != nil {
			return 0, nil, problem
		}
		return 200, s.rules[parts[0]], nil
	case http.MethodDelete:
		delete(s.rules, parts[0])
		return 204, nil, nil
	}
	return 0, nil, &httpError{404, "Not Found", ""}
}

// applyRule writes a rule as the API does: it cleans up the folders and the
// host, and it wants the credentials again when they go to another place.
func applyRule(rule, body map[string]any) *httpError {
	sameType := rule["destinationType"] == body["destinationType"]
	if s3, sent := body["s3"].(map[string]any); sent {
		before, _ := rule["s3"].(map[string]any)
		if s3["secretAccessKey"] == nil && (!sameType || before["accessKeyId"] != s3["accessKeyId"]) {
			return &httpError{400, "s3.secretAccessKey is required when accessKeyId changes", ""}
		}
		prefix := strings.Trim(s3["prefix"].(string), "/")
		if prefix != "" {
			prefix += "/"
		}
		rule["s3"] = map[string]any{"bucket": s3["bucket"], "region": s3["region"], "prefix": prefix,
			"accessKeyId": s3["accessKeyId"], "hasSecretAccessKey": true}
		rule["sftp"] = nil
	}
	if sftp, sent := body["sftp"].(map[string]any); sent {
		before, _ := rule["sftp"].(map[string]any)
		host := strings.ToLower(sftp["host"].(string))
		moved := !sameType || before["host"] != host || before["port"] != sftp["port"] || before["username"] != sftp["username"]
		if moved && sftp["password"] == nil && sftp["privateKey"] == nil {
			return &httpError{400, "sftp.password or sftp.privateKey is required when host, port or username changes", ""}
		}
		rule["sftp"] = map[string]any{"host": host, "port": sftp["port"], "username": sftp["username"],
			"remoteDir": "/" + strings.Trim(sftp["remoteDir"].(string), "/")}
		rule["s3"] = nil
	}
	copyFields(rule, body, "name", "enabled", "pathPrefix", "includePipelineFolders", "destinationType")
	return nil
}

func (s *Server) id() string {
	s.nextID++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", s.nextID)
}

func (s *Server) nameTaken(store map[string]map[string]any, name, except string) bool {
	for id, object := range store {
		if id != except && object["name"] == name {
			return true
		}
	}
	return false
}

// timeFormat is how the API writes a time.
const timeFormat = "2006-01-02T15:04:05.000Z"

func now() string { return time.Now().UTC().Format(timeFormat) }

func slug(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", "-")) + "-acme"
}

func values(store map[string]map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, object := range store {
		out = append(out, object)
	}
	slices.SortFunc(out, func(a, b map[string]any) int { return strings.Compare(a["id"].(string), b["id"].(string)) })
	return out
}

func copyFields(to, from map[string]any, names ...string) {
	for _, name := range names {
		if value, sent := from[name]; sent {
			to[name] = value
		} else if _, there := to[name]; !there {
			to[name] = nil
		}
	}
}

// listInString is how the API stores and answers an IP list.
func listInString(value any) any {
	if value == nil {
		return nil
	}
	raw, _ := json.Marshal(value)
	return string(raw)
}

// cleanKeys keeps one line per key with single spaces, or nil for no key.
func cleanKeys(value any) any {
	text, _ := value.(string)
	var lines []string
	for line := range strings.Lines(text) {
		if clean := strings.Join(strings.Fields(line), " "); clean != "" {
			lines = append(lines, clean)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return strings.Join(lines, "\n")
}
