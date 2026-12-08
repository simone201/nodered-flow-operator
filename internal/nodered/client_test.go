package nodered

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPasswordAndPrivateCA(t *testing.T) {
	var logins atomic.Int32
	var reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/admin/auth/token":
			if r.Method != http.MethodPost || r.FormValue("username") != "user" ||
				r.FormValue("password") != "password" || r.FormValue("client_id") != "node-red-admin" ||
				r.FormValue("scope") != "*" || r.FormValue("grant_type") != "password" {
				t.Error("invalid token request")
			}
			fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":3600}`, logins.Add(1))
		case "/admin/flows":
			if r.Header.Get("Node-RED-API-Version") != "v2" {
				t.Error("missing API version header")
			}
			n := reads.Add(1)
			if n == 1 || r.Header.Get("Authorization") != "Bearer token-2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"rev":"abc","flows":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	auth := Credentials{Version: "1", Username: "user", Password: "password"}
	if _, err := NewClient("http://localhost", nil, auth, "id", &Tokens{}); err == nil {
		t.Fatal("accepted password authentication over HTTP")
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	client, err := NewClient(server.URL+"/admin/", ca, auth, "id", &Tokens{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for range 2 {
		snapshot, err := client.Read(t.Context())
		if err != nil || snapshot.Revision != "abc" {
			t.Fatalf("read failed: %v, %v", snapshot, err)
		}
	}
	if logins.Load() != 2 || reads.Load() != 3 {
		t.Fatalf("expected one token renewal and reuse, got %d logins and %d reads", logins.Load(), reads.Load())
	}
}

func TestRedirectIsRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/flows" {
			t.Error("client followed redirect")
		}
		http.Redirect(w, r, "/redirected", http.StatusFound)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, Credentials{}, "id", &Tokens{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(t.Context()); err == nil {
		t.Fatal("accepted unexpected redirect")
	}
}
