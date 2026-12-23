package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
)

func TestPostClientsAddsClientAndReturnsKeyPath(t *testing.T) {
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	clientRoutes(mux, Deps{Keys: keys})

	req := httptest.NewRequest(http.MethodPost, "/clients", strings.NewReader(`{"name":"omp","harness":"omp"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"key_path":"`+keys.KeyPath("omp")+`"`) {
		t.Fatalf("reply = %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "vesta_") {
		t.Fatal("reply leaks the key")
	}
}

func TestPostClientsRejectsUnknownHarness(t *testing.T) {
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	clientRoutes(mux, Deps{Keys: keys})

	req := httptest.NewRequest(http.MethodPost, "/clients", strings.NewReader(`{"name":"x","harness":"vim"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestPostClientsOversizedBodyIs413(t *testing.T) {
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	clientRoutes(mux, Deps{Keys: keys})
	big := `{"name":"omp","harness":"omp","pad":"` + strings.Repeat("x", 2<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/clients", strings.NewReader(big))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d; want 413 for an oversized body", rec.Code)
	}
}

func TestPostClientsIOFailureIs500(t *testing.T) {
	dir := t.TempDir()
	keys, err := clients.OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	keysDir := filepath.Dir(keys.KeyPath("fresh"))
	if err := os.RemoveAll(keysDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keysDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	clientRoutes(mux, Deps{Keys: keys})
	req := httptest.NewRequest(http.MethodPost, "/clients", strings.NewReader(`{"name":"fresh","harness":"omp"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d; want 500 for a store I/O failure", rec.Code)
	}
}

func TestDeleteClientRemovesItOr404(t *testing.T) {
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("deck", "web"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	clientRoutes(mux, Deps{Keys: keys})

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/clients/deck", nil))
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != `{"named_in":[],"peers":[],"removed":"deck"}` {
		t.Fatalf("first DELETE = %d %s, want 200 with no files named", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/clients/deck", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("second DELETE = %d, want 404", rr.Code)
	}
}

// DELETE /clients/{name} lists the Harness files that still name the removed key.
func TestDeleteClientListsFilesThatStillNameItsKey(t *testing.T) {
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	models := filepath.Join(home, "models.yml")
	if err := os.WriteFile(models, []byte("providers:\n  vesta:\n    apiKey: '!cat "+keys.KeyPath("omp")+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	clientRoutes(mux, Deps{Keys: keys, Harnesses: &clients.Syncer{Keys: keys, Homes: clients.Homes{Omp: home}, ConfigDir: t.TempDir()}})

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/clients/omp", nil))
	var reply struct {
		Removed string   `json:"removed"`
		NamedIn []string `json:"named_in"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s, %v", rr.Code, rr.Body.String(), err)
	}
	if reply.Removed != "omp" || len(reply.NamedIn) != 1 || reply.NamedIn[0] != models {
		t.Fatalf("reply = %+v, want models.yml named", reply)
	}
	if _, err := os.Stat(keys.KeyPath("omp")); !os.IsNotExist(err) {
		t.Fatalf("key file remains: %v", err)
	}
}
