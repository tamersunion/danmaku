package api

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"git.hanada.info/tamersunion/danmaku/internal/config"
	"git.hanada.info/tamersunion/danmaku/internal/domain"
	"github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestOIDCLogin(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var issuer, nonce, challenge string
	mux := http.NewServeMux()
	idp := httptest.NewServer(mux)
	defer idp.Close()
	issuer = idp.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys", "end_session_endpoint": issuer + "/api/logout?tenant=shared"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != challenge {
			t.Error("wrong PKCE verifier")
		}
		claims, _ := json.Marshal(map[string]any{"iss": issuer, "sub": "immutable-id", "aud": "client", "exp": time.Now().Add(time.Minute).Unix(), "nonce": nonce, "preferred_username": "alice"})
		signed, _ := signer.Sign(claims)
		raw, _ := signed.CompactSerialize()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"access_token": "access", "token_type": "Bearer", "id_token": raw})
	})
	repo := &fakeRepository{casUser: &domain.User{ID: 7, Name: "alice", Role: 2}}
	server := testServerWithConfig(t, repo, config.Config{Admin: config.AdminSettings{MaxAgeSeconds: 60}, OIDC: config.OIDCSettings{Enabled: true, Issuer: issuer, ClientID: "client", PublicURL: "https://console.example", UsernameClaim: "preferred_username", DefaultRole: 3}})
	for _, badNonce := range []bool{false, true} {
		start := httptest.NewRecorder()
		server.Handler().ServeHTTP(start, httptest.NewRequest("GET", oidcPath+"login?returnTo=%2Fvideos", nil))
		if start.Code != 302 {
			t.Fatal(start.Body.String())
		}
		auth, _ := url.Parse(start.Header().Get("Location"))
		q := auth.Query()
		nonce = q.Get("nonce")
		challenge = q.Get("code_challenge")
		if nonce == "" || challenge == "" || q.Get("code_challenge_method") != "S256" {
			t.Fatal("missing proof parameters")
		}
		if badNonce {
			nonce = "other"
		}
		callback := oidcPath + "callback?code=test&state=" + q.Get("state")
		request := func(cookie *http.Cookie) *httptest.ResponseRecorder {
			r := httptest.NewRequest("GET", callback, nil)
			if cookie != nil {
				r.AddCookie(cookie)
			}
			w := httptest.NewRecorder()
			server.Handler().ServeHTTP(w, r)
			return w
		}
		if request(nil).Code != 400 {
			t.Fatal("accepted missing cookie")
		}
		cookie := start.Result().Cookies()[0]
		w := request(cookie)
		if badNonce {
			if w.Code != 403 {
				t.Fatal("wrong nonce accepted")
			}
		} else {
			if w.Code != 302 || w.Header().Get("Location") != "/videos" || repo.casProfile.Provider != "oidc" {
				t.Fatalf("callback %d %s", w.Code, w.Body.String())
			}
			r := httptest.NewRequest("GET", "/", nil)
			for _, c := range w.Result().Cookies() {
				r.AddCookie(c)
			}
			s, ok := server.requestSession(r)
			if !ok || s.UID != 7 || s.Role != 2 || s.Provider != "oidc" {
				t.Fatal("incorrect session")
			}
			r.URL.Path = "/api/admin/logout"
			out := httptest.NewRecorder()
			server.Handler().ServeHTTP(out, r)
			loc, err := out.Result().Location()
			if err != nil || out.Code != 302 || loc.Scheme+"://"+loc.Host+loc.Path != issuer+"/api/logout" || loc.Query().Get("client_id") != "client" || loc.Query().Get("tenant") != "shared" || loc.Query().Get("post_logout_redirect_uri") != "https://console.example"+oidcPath+"callback" {
				t.Fatalf("logout response: %d %v", out.Code, loc)
			}
			cleared := map[string]bool{}
			for _, c := range out.Result().Cookies() {
				cleared[c.Name] = c.MaxAge < 0
			}
			if !cleared[sessionCookie] || !cleared[roleCookie] {
				t.Fatal("local cookies not cleared")
			}
			landing := httptest.NewRecorder()
			server.Handler().ServeHTTP(landing, httptest.NewRequest("GET", oidcPath+"callback?state="+url.QueryEscape(loc.Query().Get("state")), nil))
			if landing.Code != 302 || landing.Header().Get("Location") != "/login?skipsso=true" || len(landing.Result().Cookies()) != 0 {
				t.Fatal("unexpected logout landing")
			}
		}
		if request(cookie).Code != 400 {
			t.Fatal("reused flow")
		}
	}
}
