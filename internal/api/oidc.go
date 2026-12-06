package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"git.hanada.info/tamersunion/danmaku/internal/domain"
	"git.hanada.info/tamersunion/danmaku/internal/store"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const oidcPath = "/api/auth/oidc/"
const flowCookie = "DanmakuOIDCFlow"
const logoutReturnState = "signed-out"

// Use front-channel navigation so Casdoor receives its own browser cookie.
// No ID/access token or client secret needs to enter browser history.
func (s *Server) redirectOIDCLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	p, err := s.oidcProvider(ctx)
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err == nil && p.Claims(&meta) == nil {
		u, err := url.Parse(meta.EndSession)
		issuer, _ := url.Parse(s.config.OIDC.Issuer)
		if err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || (issuer != nil && issuer.Scheme == "http" && u.Scheme == "http" && u.Host == issuer.Host)) {
			q := u.Query()
			q.Set("client_id", s.config.OIDC.ClientID)
			q.Set("post_logout_redirect_uri", strings.TrimRight(s.config.OIDC.PublicURL, "/")+oidcPath+"callback")
			q.Set("state", logoutReturnState)
			u.RawQuery = q.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
			return
		}
	}
	http.Error(w, "已退出弹幕控制台，但无法获取身份服务的退出地址，请到身份服务退出", http.StatusBadGateway)
}

type oidcFlow struct {
	browser, nonce, verifier, returnTo string
	expires                            time.Time
}
type oidcFlows struct {
	mu        sync.Mutex
	pending   map[string]oidcFlow
	discovery sync.Mutex
	provider  *oidc.Provider
}

func (s *Server) oidcProvider(ctx context.Context) (*oidc.Provider, error) {
	f := &s.oidcFlows
	f.discovery.Lock()
	defer f.discovery.Unlock()
	if f.provider != nil {
		return f.provider, nil
	}
	p, err := oidc.NewProvider(ctx, s.config.OIDC.Issuer)
	if err == nil {
		f.provider = p
	}
	return p, err
}

func (s *Server) serveOIDC(w http.ResponseWriter, r *http.Request) {
	s.noStore(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	cfg := s.config.OIDC
	if !cfg.Enabled {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path != oidcPath+"login" && path != oidcPath+"callback" {
		http.NotFound(w, r)
		return
	}
	// The registered callback doubles as a landing page after logout. This
	// branch only navigates to a fixed page; it cannot create or clear a session.
	q := r.URL.Query()
	if path == oidcPath+"callback" && q.Get("state") == logoutReturnState && !q.Has("code") && !q.Has("error") {
		http.Redirect(w, r, "/login?skipsso=true", http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	p, err := s.oidcProvider(ctx)
	if err != nil {
		http.Error(w, "OIDC discovery unavailable", 502)
		return
	}
	oauth := oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: strings.TrimRight(cfg.PublicURL, "/") + oidcPath + "callback", Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
	if cfg.ClientSecret == "" {
		oauth.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	cookie := http.Cookie{Name: flowCookie, Path: oidcPath, HttpOnly: true, Secure: strings.HasPrefix(cfg.PublicURL, "https://"), SameSite: http.SameSiteLaxMode}
	f := &s.oidcFlows
	if path == oidcPath+"login" {
		state := oauth2.GenerateVerifier()
		flow := oidcFlow{oauth2.GenerateVerifier(), oauth2.GenerateVerifier(), oauth2.GenerateVerifier(), safeReturnTo(r.URL.Query().Get("returnTo")), time.Now().Add(5 * time.Minute)}
		f.mu.Lock()
		if f.pending == nil {
			f.pending = make(map[string]oidcFlow)
		}
		for k, v := range f.pending {
			if !time.Now().Before(v.expires) {
				delete(f.pending, k)
			}
		}
		if len(f.pending) >= 4096 {
			f.mu.Unlock()
			http.Error(w, "too many pending logins", 429)
			return
		}
		f.pending[state] = flow
		f.mu.Unlock()
		cookie.Value = flow.browser
		cookie.MaxAge = 300
		http.SetCookie(w, &cookie)
		http.Redirect(w, r, oauth.AuthCodeURL(state, oidc.Nonce(flow.nonce), oauth2.S256ChallengeOption(flow.verifier)), 302)
		return
	}
	browser, err := r.Cookie(flowCookie)
	if err != nil {
		http.Error(w, "invalid login state", 400)
		return
	}
	state := r.URL.Query().Get("state")
	f.mu.Lock()
	flow, ok := f.pending[state]
	ok = ok && time.Now().Before(flow.expires) && subtle.ConstantTimeCompare([]byte(browser.Value), []byte(flow.browser)) == 1
	if ok {
		delete(f.pending, state)
	}
	f.mu.Unlock()
	if !ok {
		http.Error(w, "invalid or expired login state", 400)
		return
	}
	cookie.MaxAge = -1
	http.SetCookie(w, &cookie)
	code := r.URL.Query().Get("code")
	if code == "" || r.URL.Query().Has("error") {
		http.Error(w, "OIDC login not authorized", 403)
		return
	}
	token, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(flow.verifier))
	if err != nil {
		http.Error(w, "OIDC code exchange failed", 502)
		return
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := p.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(ctx, raw)
	if err != nil || id.Subject == "" || id.Nonce != flow.nonce {
		http.Error(w, "invalid OIDC identity", 403)
		return
	}
	var claims map[string]any
	if id.Claims(&claims) != nil {
		http.Error(w, "invalid OIDC claims", 403)
		return
	}
	get := func(k string) string { v, _ := claims[k].(string); return strings.TrimSpace(v) }
	if get(cfg.UsernameClaim) == "" {
		info, err := p.UserInfo(ctx, oauth2.StaticTokenSource(token))
		if err != nil || info.Subject != id.Subject || info.Claims(&claims) != nil {
			http.Error(w, "OIDC user information unavailable", 403)
			return
		}
	}
	name := get(cfg.UsernameClaim)
	if name == "" || len([]rune(name)) > 16 {
		http.Error(w, "OIDC username must contain 1 to 16 characters", 403)
		return
	}
	key := sha256.Sum256([]byte(id.Issuer + "\x00" + id.Subject))
	profile := domain.CASProfile{Provider: "oidc", Subject: "oidc:" + hex.EncodeToString(key[:]), UserName: name, DisplayName: get("name"), Email: get("email"), Avatar: get("picture")}
	u, _, err := s.repository.UpsertCASUser(ctx, profile, cfg.DefaultRole, cfg.AutoCreateUsers)
	if err != nil {
		if errors.Is(err, store.ErrCASUserNotFound) || errors.Is(err, store.ErrCASIdentityConflict) || errors.Is(err, store.ErrUserDisabled) {
			http.Error(w, "OIDC account not permitted", 403)
		} else {
			s.writeError(w, err)
		}
		return
	}
	err = s.setSession(w, session{UID: u.ID, User: u.Name, Role: u.Role, Provider: "oidc", Issuer: id.Issuer, DisplayName: profile.DisplayName, Email: profile.Email, Avatar: profile.Avatar}, time.Duration(s.config.Admin.MaxAgeSeconds)*time.Second)
	if err != nil {
		s.writeError(w, err)
		return
	}
	http.Redirect(w, r, flow.returnTo, 302)
}
