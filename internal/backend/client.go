/*
Copyright 2026 reachlin.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package backend is a minimal HTTP client for the auto-ontology backend REST
// API (the subset the operator reconciles against).
package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to the auto-ontology backend.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// New builds a Client. token may be empty for direct backend access.
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

// ConnectionRequest is the payload the backend accepts for POST /api/connections.
// The backend stores structured fields (its UI-form shape) and builds the
// connector DSN itself, so never send a prebuilt connection_string.
type ConnectionRequest struct {
	Database   string
	Type       string
	Host       string
	Port       string
	User       string
	Password   string
	TableAllow []string
	TableDeny  []string
}

// ParsePostgresDSN converts a postgresql://user:password@host:port/database
// connection string (the shape users put in Secrets) into the structured
// ConnectionRequest the backend API expects. Password and user may be empty
// only when the backend tolerates them (it does not for postgres, but this
// function stays shape-agnostic).
func ParsePostgresDSN(dsn string) (ConnectionRequest, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return ConnectionRequest{}, fmt.Errorf("parse dsn: %w", err)
	}
	if u.Scheme != "postgresql" && u.Scheme != "postgres" {
		return ConnectionRequest{}, fmt.Errorf("unsupported dsn scheme %q", u.Scheme)
	}
	req := ConnectionRequest{
		Type:     "postgresql",
		Database: strings.TrimPrefix(u.Path, "/"),
		Host:     u.Hostname(),
		Port:     u.Port(),
	}
	if u.User != nil {
		req.User = u.User.Username()
		req.Password, _ = u.User.Password()
	}
	return req, nil
}

// Connection is the credential-free representation the backend returns.
type Connection struct {
	DatabaseName string         `json:"database_name"`
	Connection   map[string]any `json:"connection"`
}

// Database is one row of GET /api/datasources/dbs.
type Database struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	NumOfSchemas int    `json:"num_of_schemas"`
	Pulled       string `json:"pulled"`
}

// CompilationStatus is the response of GET /api/semantic-compilation/status.
type CompilationStatus struct {
	Calculated    bool   `json:"calculated"`
	Running       bool   `json:"running"`
	LastSuccessAt string `json:"last_success_at"`
	LastFailureAt string `json:"last_failure_at"`
}

// ImportConflict mirrors one entry of the backend's typed 409 conflict
// envelope (POST /api/model/import).
type ImportConflict struct {
	Kind        string   `json:"kind"`
	ExistingIds []string `json:"existing_ids"`
	EntityType  string   `json:"entity_type"`
	ProposedId  string   `json:"proposed_id"`
	Path        []string `json:"path"`
}

// ImportConflictError carries the backend's 409 detail; the operator
// surfaces it, never auto-resolves it.
type ImportConflictError struct {
	Conflicts  []ImportConflict
	Resolution string
}

func (e *ImportConflictError) Error() string {
	return fmt.Sprintf("model import conflict: %d conflict(s) — %s", len(e.Conflicts), e.Resolution)
}

// ImportModel uploads one Ossie YAML document (the semantic model document
// with its datasets) to the backend. replace selects the backend's replace
// semantics (the backend defaults to true, so the flag is always sent
// explicitly).
func (c *Client) ImportModel(data []byte, replace bool) error {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "ossie-model.yaml")
	if err != nil {
		return fmt.Errorf("build multipart: %w", err)
	}
	if _, err := part.Write(data); err != nil {
		return fmt.Errorf("write multipart: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("close multipart: %w", err)
	}

	url := fmt.Sprintf("%s/api/model/import?replace=%t&embed=true", c.BaseURL, replace)
	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("call backend: %w", err)
	}
	defer resp.Body.Close()
	respData, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusConflict {
		var envelope struct {
			Detail struct {
				Code       string           `json:"code"`
				Conflicts  []ImportConflict `json:"conflicts"`
				Resolution string           `json:"resolution"`
			} `json:"detail"`
		}
		if err := json.Unmarshal(respData, &envelope); err == nil && len(envelope.Detail.Conflicts) > 0 {
			return &ImportConflictError{
				Conflicts:  envelope.Detail.Conflicts,
				Resolution: envelope.Detail.Resolution,
			}
		}
	}
	return &APIError{Method: http.MethodPost, Path: "/api/model/import", Status: resp.StatusCode, Body: string(respData)}
}

// ListConnections returns every configured connection (credential-free).
func (c *Client) ListConnections() ([]Connection, error) {
	var resp struct {
		Data []Connection `json:"data"`
	}
	if err := c.do(http.MethodGet, "/api/connections", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// CreateConnection registers a database connection with the backend.
func (c *Client) CreateConnection(req ConnectionRequest) error {
	conn := map[string]any{
		"database": req.Database,
		"type":     req.Type,
		"host":     req.Host,
		"user":     req.User,
		"password": req.Password,
	}
	if req.Port != "" {
		conn["port"] = req.Port
	}
	if len(req.TableAllow) > 0 {
		conn["table_allow"] = req.TableAllow
	}
	if len(req.TableDeny) > 0 {
		conn["table_deny"] = req.TableDeny
	}
	body := map[string]any{"connection": conn}
	return c.do(http.MethodPost, "/api/connections", body, nil)
}

// DeleteConnection removes a connection; a missing connection is not an error.
func (c *Client) DeleteConnection(name string) error {
	err := c.do(http.MethodDelete, "/api/connections/"+name, nil, nil)
	if err != nil && !IsNotFound(err) {
		return err
	}
	return nil
}

// TriggerCompilation asks the ingestion service to run semantic compilation.
func (c *Client) TriggerCompilation() error {
	return c.do(http.MethodPost, "/api/semantic-compilation/trigger", nil, nil)
}

// GetCompilationStatus reports the current compilation state.
func (c *Client) GetCompilationStatus() (CompilationStatus, error) {
	var status CompilationStatus
	if err := c.do(http.MethodGet, "/api/semantic-compilation/status", nil, &status); err != nil {
		return CompilationStatus{}, err
	}
	return status, nil
}

// ListDatabases returns the ingested databases.
func (c *Client) ListDatabases() ([]Database, error) {
	var resp struct {
		Data []Database `json:"data"`
	}
	if err := c.do(http.MethodGet, "/api/datasources/dbs", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// CountTables sums per-schema table counts for a database. The backend's
// schemas endpoint already carries tables_count per schema, so this is a
// single hop.
func (c *Client) CountTables(dbID string) (int, error) {
	var schemas struct {
		Schemas []struct {
			TablesCount int `json:"tables_count"`
		} `json:"schemas"`
	}
	if err := c.do(http.MethodGet, "/api/schemas/"+dbID, nil, &schemas); err != nil {
		return 0, err
	}
	total := 0
	for _, s := range schemas.Schemas {
		total += s.TablesCount
	}
	return total, nil
}

// APIError is a non-2xx response from the backend.
type APIError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("backend %s %s: %d %s", e.Method, e.Path, e.Status, e.Body)
}

// IsNotFound reports whether err is a 404 APIError.
func IsNotFound(err error) bool {
	apiErr, ok := err.(*APIError)
	return ok && apiErr.Status == http.StatusNotFound
}

func (c *Client) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.BaseURL+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("call backend: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Method: method, Path: path, Status: resp.StatusCode, Body: string(data)}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}
