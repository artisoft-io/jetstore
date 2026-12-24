package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/user"
	jwt "github.com/golang-jwt/jwt/v5"
)

// tokenEchoChain is authh in front of a handler that answers as the action
// endpoints do: addToken puts the refreshed token, if any, into the body.
func tokenEchoChain(called *bool) http.HandlerFunc {
	return jsonh(corsh(authh(func(w http.ResponseWriter, r *http.Request) {
		*called = true
		results := map[string]any{}
		addToken(r, &results)
		JSON(w, http.StatusOK, results)
	})))
}

func postWithToken(t *testing.T, token string, background bool) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/dataTable", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+token)
	if background {
		req.Header.Set(BackgroundRequestHeader, "true")
	}
	// A Token header the client sends itself must never come back as the token.
	req.Header.Set("Token", "client-supplied")
	rec := httptest.NewRecorder()
	called := false
	tokenEchoChain(&called)(rec, req)
	return rec, called
}

func replyToken(t *testing.T, rec *httptest.ResponseRecorder) (string, bool) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("reply is not json: %q", rec.Body.String())
	}
	token, ok := body["token"].(string)
	return token, ok
}

func TestAuthhRefreshesTheTokenOfAUserRequest(t *testing.T) {
	withDocsTokenSettings(t)
	rec, called := postWithToken(t, validDocsToken(t), false)
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("got %d (handler called %v), want 200", rec.Code, called)
	}
	token, ok := replyToken(t, rec)
	if !ok {
		t.Fatalf("a user request got no refreshed token: %s", rec.Body.String())
	}
	if email, err := user.TokenStringValid(token); err != nil || email != "someone@example.com" {
		t.Errorf("refreshed token is not a valid token for the caller: %q, %v", email, err)
	}
}

func TestAuthhMintsNoTokenForABackgroundRequest(t *testing.T) {
	withDocsTokenSettings(t)
	rec, called := postWithToken(t, validDocsToken(t), true)
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("got %d (handler called %v), want 200", rec.Code, called)
	}
	if token, ok := replyToken(t, rec); ok {
		t.Errorf("a background request got a token back: %q", token)
	}
}

func TestAuthhRefusesABackgroundRequestWithAnExpiredToken(t *testing.T) {
	withDocsTokenSettings(t)
	expired := signedToken(t, jwt.SigningMethodHS256, []byte(docsTestSecret),
		jwt.MapClaims{"email": "someone@example.com", "exp": time.Now().Add(-time.Minute).Unix()})
	for _, background := range []bool{false, true} {
		rec, called := postWithToken(t, expired, background)
		if rec.Code != http.StatusUnauthorized || called {
			t.Errorf("background %v: got %d (handler called %v), want 401", background, rec.Code, called)
		}
	}
}

func TestAuthenticatedRoutesAllowTheBackgroundHeader(t *testing.T) {
	if !strings.Contains(authedAllowedHeaders, BackgroundRequestHeader) {
		t.Fatalf("authedAllowedHeaders %q does not list %s", authedAllowedHeaders, BackgroundRequestHeader)
	}
	rec := httptest.NewRecorder()
	OptionConfig{AllowedMethods: "POST, OPTIONS", AllowedHeaders: authedAllowedHeaders}.
		options(rec, httptest.NewRequest(http.MethodOptions, "/pipelineHold", nil))
	if got := rec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, BackgroundRequestHeader) {
		t.Errorf("preflight allows %q, without %s", got, BackgroundRequestHeader)
	}
}
