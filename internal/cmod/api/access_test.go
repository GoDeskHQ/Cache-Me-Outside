package api

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestV1AliasAndExposure(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client()
	c.do("GET", "/api/v1/health", nil).want(t, 200)
	for _, p := range []string{"/openapi.json", "/swagger", "/docs", "/metrics", "/debug", "/api/v1/openapi.json"} {
		if r := c.do("GET", p, nil); r.code != 404 {
			t.Errorf("%s = %d, want 404", p, r.code)
		}
	}
}

func TestScopedUserTokens(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("scoped@example.com")
	r := u.do("POST", "/api/v1/account/tokens/scoped", map[string]any{"name": "reader", "scopes": []string{"instances:read"}}).want(t, 201)
	tok, _ := r.m["token"].(string)
	if !strings.HasPrefix(tok, tokenPrefix) {
		t.Fatalf("token prefix: %s", r.raw)
	}
	b := e.client()
	b.bearer = tok
	b.do("GET", "/api/v1/instances", nil).want(t, 200)
	b.do("POST", "/api/v1/instances", map[string]any{"name": "x"}).want(t, 403)
	b.do("GET", "/api/v1/memory/banks", nil).want(t, 403)
	// A scoped token cannot mint new tokens.
	b.do("POST", "/api/v1/account/tokens/scoped", map[string]any{"name": "esc"}).want(t, 403)
	if r := u.do("POST", "/api/account/tokens/scoped", map[string]any{"name": "bad", "scopes": []string{"admin:users:read"}}); r.code != 400 {
		t.Fatalf("user token accepted admin scope: %d", r.code)
	}
	list := u.do("GET", "/api/v1/account/tokens/scoped", nil).want(t, 200)
	if strings.Contains(list.raw, tok) {
		t.Fatal("raw token leaked in list")
	}
	id := r.obj("token_info")["id"].(string)
	u.do("DELETE", "/api/v1/account/tokens/scoped/"+id, nil).want(t, 204)
	b.do("GET", "/api/v1/instances", nil).want(t, 401)
}

func TestAdminTokens(t *testing.T) {
	e := newEnv(t, nil)
	adm := e.user("boss@example.com")
	usr := e.user("plain@example.com")
	au, err := e.db.UserByEmail(t.Context(), "boss@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetUserFlags(t.Context(), au.ID, "admin", true, false); err != nil {
		t.Fatal(err)
	}
	usr.do("GET", "/api/v1/admin/tokens", nil).want(t, 403)
	g := adm.do("POST", "/api/v1/admin/tokens", map[string]any{"name": "godesk-global", "kind": "global"}).want(t, 201)
	gtok := g.m["token"].(string)
	f := adm.do("POST", "/api/v1/admin/tokens", map[string]any{"name": "audit-only", "kind": "fine", "scopes": []string{"admin:audit:read"}}).want(t, 201)
	ftok := f.m["token"].(string)
	gc := e.client()
	gc.bearer = gtok
	gc.do("GET", "/api/v1/admin/users", nil).want(t, 200)
	gc.do("GET", "/api/v1/instances", nil).want(t, 200)
	fc := e.client()
	fc.bearer = ftok
	fc.do("GET", "/api/v1/admin/audit", nil).want(t, 200)
	fc.do("GET", "/api/v1/admin/users", nil).want(t, 403)
	fc.do("POST", "/api/v1/admin/tokens", map[string]any{"name": "esc", "kind": "global"}).want(t, 403)
	lst := adm.do("GET", "/api/admin/tokens", nil).want(t, 200)
	if strings.Contains(lst.raw, gtok) || strings.Contains(lst.raw, ftok) {
		t.Fatal("raw admin token leaked in list")
	}
	adm.do("DELETE", "/api/v1/admin/tokens/"+f.obj("token_info")["id"].(string), nil).want(t, 204)
	fc.do("GET", "/api/v1/admin/audit", nil).want(t, 401)
}

func TestOAuthAuthorizePKCE(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("oauth@example.com")
	cr := u.do("POST", "/api/v1/account/oauth-clients", map[string]any{"name": "Example Connector", "redirect_uris": []string{"https://connector.example/callback"}}).want(t, 201)
	cid := cr.obj("client")["id"].(string)
	verifier := strings.Repeat("v", 64)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	q := url.Values{"response_type": {"code"}, "client_id": {cid}, "redirect_uri": {"https://connector.example/callback"}, "scope": {"instances:read account:read"}, "state": {"xyz"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	info := u.do("GET", "/api/v1/oauth/authorize-info?"+q.Encode(), nil).want(t, 200)
	if info.obj("client")["name"] != "Example Connector" {
		t.Fatalf("info %s", info.raw)
	}
	e.client().do("GET", "/api/oauth/authorize-info?"+q.Encode(), nil).want(t, 401)
	bad := url.Values{}
	for k, v := range q {
		bad[k] = v
	}
	bad.Set("redirect_uri", "https://evil.example/cb")
	u.do("GET", "/api/oauth/authorize-info?"+bad.Encode(), nil).want(t, 400)
	noPKCE := url.Values{}
	for k, v := range q {
		noPKCE[k] = v
	}
	noPKCE.Set("code_challenge_method", "plain")
	u.do("GET", "/api/oauth/authorize-info?"+noPKCE.Encode(), nil).want(t, 400)

	body := map[string]any{"response_type": "code", "client_id": cid, "redirect_uri": "https://connector.example/callback", "scope": "instances:read account:read", "state": "xyz", "code_challenge": challenge, "code_challenge_method": "S256", "decision": "approve"}
	dec := u.do("POST", "/api/v1/oauth/authorize", body).want(t, 200)
	ru, _ := url.Parse(dec.m["redirect"].(string))
	code := ru.Query().Get("code")
	if code == "" || ru.Query().Get("state") != "xyz" {
		t.Fatalf("redirect %s", dec.raw)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"https://connector.example/callback"}, "client_id": {cid}, "code_verifier": {strings.Repeat("w", 64)}}
	post := func(v url.Values) resp {
		req, _ := http.NewRequest("POST", e.srv.URL+"/oauth/token", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return resp{code: res.StatusCode}
	}
	post(form).want(t, 400) // wrong verifier consumes? code already used below
	// code is single-use, so a fresh approval is needed after the failed attempt
	dec = u.do("POST", "/api/oauth/authorize", body).want(t, 200)
	ru, _ = url.Parse(dec.m["redirect"].(string))
	form.Set("code", ru.Query().Get("code"))
	form.Set("code_verifier", verifier)
	tr := u.do("POST", "/oauth/token", map[string]any{"grant_type": "authorization_code", "code": form.Get("code"), "redirect_uri": form.Get("redirect_uri"), "client_id": cid, "code_verifier": verifier}).want(t, 200)
	at := tr.m["access_token"].(string)
	rt := tr.m["refresh_token"].(string)
	oc := e.client()
	oc.bearer = at
	oc.do("GET", "/api/v1/instances", nil).want(t, 200)
	oc.do("POST", "/api/v1/instances", map[string]any{"name": "x"}).want(t, 403)
	oc.do("GET", "/api/v1/admin/users", nil).want(t, 403)
	// replay of the code fails
	u.do("POST", "/oauth/token", map[string]any{"grant_type": "authorization_code", "code": form.Get("code"), "redirect_uri": form.Get("redirect_uri"), "client_id": cid, "code_verifier": verifier}).want(t, 400)
	ref := u.do("POST", "/api/v1/oauth/token", map[string]any{"grant_type": "refresh_token", "refresh_token": rt, "client_id": cid}).want(t, 200)
	at2 := ref.m["access_token"].(string)
	oc.do("GET", "/api/v1/instances", nil).want(t, 401) // rotated
	apps := u.do("GET", "/api/v1/account/connected-apps", nil).want(t, 200)
	list, _ := apps.m["connected_apps"].([]any)
	if len(list) != 1 {
		t.Fatalf("connected apps %s", apps.raw)
	}
	gid := list[0].(map[string]any)["id"].(string)
	u.do("DELETE", "/api/v1/account/connected-apps/"+gid, nil).want(t, 204)
	oc.bearer = at2
	oc.do("GET", "/api/v1/instances", nil).want(t, 401)

	// deny
	body["decision"] = "deny"
	d := u.do("POST", "/api/oauth/authorize", body).want(t, 200)
	if !strings.Contains(d.m["redirect"].(string), "error=access_denied") {
		t.Fatalf("deny %s", d.raw)
	}
}

func TestIdempotencyKey(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("idem@example.com")
	a := u.do("POST", "/api/v1/account/tokens/scoped", map[string]any{"name": "one"}, "Idempotency-Key", "k1").want(t, 201)
	b := u.do("POST", "/api/v1/account/tokens/scoped", map[string]any{"name": "one"}, "Idempotency-Key", "k1").want(t, 201)
	if a.m["token"] != b.m["token"] || b.h.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("idempotent replay failed: %s / %s", a.raw, b.raw)
	}
	u.do("POST", "/api/v1/account/tokens/scoped", map[string]any{"name": "two"}, "Idempotency-Key", "k1").want(t, 409)
}
