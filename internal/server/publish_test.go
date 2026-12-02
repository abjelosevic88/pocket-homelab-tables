package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abjelosevic88/pocket-homelab-tables/internal/config"
)

// publishLinks starts Tables behind a fake Core whose pcx_<who>_<app>_<scope>
// tokens are links from <app> acting for alice@ or bob@ with one scope
// (publish = tables:publish, write = tables:write).
func publishLinks(t *testing.T) *app {
	t.Helper()
	coreSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/auth/introspect" {
			io.WriteString(w, `{}`)
			return
		}
		var in struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		parts := strings.SplitN(strings.TrimPrefix(in.Token, "pcx_"), "_", 3)
		if len(parts) != 3 {
			io.WriteString(w, `{"active":false}`)
			return
		}
		scope := map[string]string{"publish": scopePublish, "write": "tables:write"}[parts[2]]
		email := parts[0] + "@example.com"
		fmt.Fprintf(w, `{"active":true,"kind":"delegated","scope":%q,"audience":"tables","user":{"id":1,"sub":%q,"email":%q,"name":%q,"role":"member"},"app":{"id":7,"slug":%q,"name":"Pocket %s"}}`,
			scope, email, email, parts[0], parts[1], parts[1])
	}))
	t.Cleanup(coreSrv.Close)
	return newApp(t, func(c *config.Config) { c.CoreURL = coreSrv.URL })
}

// An app with tables:publish keeps a base of its own: it makes it, adds,
// changes and removes its rows there, and reaches nothing else.
func TestPublishScope(t *testing.T) {
	a := publishLinks(t)
	pub := "pcx_alice_insights_publish"
	spec := map[string]any{"spec": map[string]any{"name": "Pocket Insights", "tables": []any{map[string]any{"name": "Frequent stops", "fields": []any{
		map[string]any{"name": "Place", "type": "text"}, map[string]any{"name": "Stays", "type": "number"}}}}}}
	b := a.expect(201, pub, "POST", "/api/v1/bases/build", spec)
	if b["template"] != "app:insights" {
		t.Fatalf("base not marked as the app's: %v", b)
	}
	tables := b["tables"].([]any)
	tid := itoa(int64(num(tables[0].(map[string]any), "id")))
	// rows: add (twice with one ref = one row), change, remove
	row := a.expect(201, pub, "POST", "/api/v1/tables/"+tid+"/records", map[string]any{"values": map[string]any{"Place": "Café", "Stays": 4}, "ref": "frequent-stops:1"})
	a.expect(200, pub, "POST", "/api/v1/tables/"+tid+"/records", map[string]any{"values": map[string]any{"Place": "Café", "Stays": 4}, "ref": "frequent-stops:1"})
	a.expect(200, pub, "PUT", "/api/v1/records/"+id(row), map[string]any{"values": map[string]any{"Stays": 5}})
	if got := a.expect(200, pub, "GET", "/api/v1/tables/"+tid, nil); got["others"] != nil {
		t.Fatalf("another app sees the names of the person's other tables: %v", got["others"])
	}
	// the person's own base and rows stay out of reach
	own := a.ok(a.alice, "POST", "/api/v1/bases", map[string]any{"name": "Mine"})
	sheet := a.ok(a.alice, "POST", "/api/v1/bases/"+id(own)+"/tables", map[string]any{"name": "Private"})
	mine := a.ok(a.alice, "POST", "/api/v1/tables/"+id(sheet)+"/records", map[string]any{"values": map[string]any{}})
	a.expect(403, pub, "GET", "/api/v1/tables/"+id(sheet), nil)
	a.expect(403, pub, "POST", "/api/v1/tables/"+id(sheet)+"/records", map[string]any{"values": map[string]any{}})
	a.expect(403, pub, "PUT", "/api/v1/records/"+id(mine), map[string]any{"values": map[string]any{}})
	a.expect(403, pub, "DELETE", "/api/v1/records/"+id(mine), nil)
	a.expect(403, pub, "POST", "/api/v1/bases/build", map[string]any{"spec": spec["spec"], "base_id": num(own, "id")})
	a.expect(403, pub, "GET", "/api/v1/bases", nil)
	a.expect(403, pub, "GET", "/api/v1/tables/"+tid+"/records", nil)
	// a row the person added to the app's base is theirs: the app cannot change it
	theirs := a.ok(a.alice, "POST", "/api/v1/tables/"+tid+"/records", map[string]any{"values": map[string]any{"Place": "Mine"}})
	a.expect(403, pub, "PUT", "/api/v1/records/"+id(theirs), map[string]any{"values": map[string]any{"Stays": 1}})
	// another app's publish link cannot reach Insights' base
	a.expect(403, "pcx_alice_flows_publish", "POST", "/api/v1/tables/"+tid+"/records", map[string]any{"values": map[string]any{}})
	// another person's link cannot either
	a.expect(403, "pcx_bob_insights_publish", "GET", "/api/v1/tables/"+tid, nil)
	a.expect(204, pub, "DELETE", "/api/v1/records/"+id(row), nil)
	// tables:write alone still cannot delete
	a.expect(403, "pcx_alice_forms_write", "DELETE", "/api/v1/records/"+id(theirs), nil)
}
