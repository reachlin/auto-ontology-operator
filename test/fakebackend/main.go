// Copyright 2026 reachlin.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Command fakebackend is an in-memory stand-in for the auto-ontology backend
// REST API, used by the CI smoke test (and local e2e) so operator behavior can
// be exercised without deploying the full auto-ontology stack or any model
// keys.
//
// It implements exactly the endpoints the operator's backend client calls:
//
//	GET    /api/connections                     -> list (from in-memory state)
//	POST   /api/connections                     -> create (201)
//	DELETE /api/connections/{name}              -> delete (404 tolerated)
//	POST   /api/semantic-compilation/trigger    -> 202 accepted
//	GET    /api/semantic-compilation/status     -> fixed success state
//	GET    /api/datasources/dbs                 -> one database row
//	GET    /api/schemas/{db_id}                 -> two schema rows
//	GET    /api/tables/{schema_id}              -> count 51
//
// A created connection also "ingests": the database row appears in
// /api/datasources/dbs so the Ingested condition can flip to True.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

type server struct {
	mu          sync.Mutex
	connections map[string]bool
	databases   []map[string]any
	created     []string
	deleted     []string
}

func main() {
	s := &server{
		connections: map[string]bool{},
		// Starts empty: database rows appear when the operator POSTs a
		// connection, so the smoke test observes the full
		// create -> ingest -> Ready loop.
	}
	http.HandleFunc("/", s.route)
	log.Println("fakebackend listening on :8000")
	log.Fatal(http.ListenAndServe(":8000", nil))
}

func (s *server) route(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/api/connections":
		data := []map[string]any{}
		for name := range s.connections {
			data = append(data, map[string]any{"database_name": name})
		}
		write(w, http.StatusOK, map[string]any{"data": data, "count": len(data)})

	case r.Method == http.MethodPost && path == "/api/connections":
		var body struct {
			Connection struct {
				Database string `json:"database"`
			} `json:"connection"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Connection.Database == "" {
			write(w, http.StatusUnprocessableEntity, map[string]any{"detail": "missing database"})
			return
		}
		name := body.Connection.Database
		s.connections[name] = true
		s.created = append(s.created, name)
		// "Ingest" the connection so the operator sees catalog rows.
		s.databases = append(s.databases, map[string]any{
			"id":             "db-" + name,
			"name":           name,
			"num_of_schemas": 2,
			"pulled":         time.Now().UTC().Format(time.RFC3339),
		})
		write(w, http.StatusCreated, map[string]any{"data": map[string]any{"database_name": name}})

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/connections/"):
		name := strings.TrimPrefix(path, "/api/connections/")
		if _, ok := s.connections[name]; !ok {
			write(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
			return
		}
		delete(s.connections, name)
		s.deleted = append(s.deleted, name)
		write(w, http.StatusOK, map[string]any{"data": nil})

	case r.Method == http.MethodPost && path == "/api/semantic-compilation/trigger":
		write(w, http.StatusAccepted, map[string]any{"status": "accepted"})

	case r.Method == http.MethodGet && path == "/api/semantic-compilation/status":
		write(w, http.StatusOK, map[string]any{
			"calculated":      true,
			"running":         false,
			"last_success_at": time.Now().UTC().Format(time.RFC3339),
			"last_failure_at": nil,
		})

	case r.Method == http.MethodGet && path == "/api/datasources/dbs":
		write(w, http.StatusOK, map[string]any{"data": s.databases, "count": len(s.databases)})

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/schemas/"):
		// Mirrors the real backend: schemas[] with tables_count per schema.
		write(w, http.StatusOK, map[string]any{"schemas": []map[string]any{
			{"id": "schema-a", "schema_name": "sales", "tables_count": 51},
			{"id": "schema-b", "schema_name": "warehouse", "tables_count": 51},
		}})

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/tables/"):
		write(w, http.StatusOK, map[string]any{"count": 51, "data": nil})

	case r.Method == http.MethodPost && path == "/api/model/import":
		// The operator sends one Ossie YAML document as multipart; the fake
		// accepts any body and reports success.
		write(w, http.StatusOK, map[string]any{"data": nil})

	case r.Method == http.MethodGet && path == "/health":
		write(w, http.StatusOK, map[string]any{"status": "ok"})

	default:
		write(w, http.StatusNotFound, map[string]any{"detail": fmt.Sprintf("Not Found: %s %s", r.Method, path)})
	}
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
