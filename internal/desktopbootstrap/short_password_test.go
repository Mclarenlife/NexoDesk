package desktopbootstrap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"nexodesk/internal/desktopbootstrap"
)

func TestFirstBindingAcceptsExistingThirteenBytePassword(t *testing.T) {
	srv := newServer(t)
	post := func(path string, body any, cookie, csrf string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", srv.endpoint.URL)
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
			r.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		srv.backend.Handler().ServeHTTP(w, r)
		return w
	}
	login := post("/api/v1/auth/login", map[string]string{"password": password}, "", "")
	if login.Code != 200 {
		t.Fatal(login.Code, login.Body.String())
	}
	var auth struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.Unmarshal(login.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	short := "test-new-1234"
	if len(short) != 13 {
		t.Fatal("fixture must be 13 bytes")
	}
	changed := post("/api/v1/auth/password", map[string]string{"current_password": password, "new_password": short}, login.Result().Cookies()[0].String(), auth.CSRF)
	if changed.Code != 200 {
		t.Fatal(changed.Code, changed.Body.String())
	}
	req := request()
	req.Password = short
	result, err := desktopbootstrap.Run(context.Background(), desktopbootstrap.Config{Server: srv.endpoint.URL, DataDir: t.TempDir(), Dev: true}, req)
	if err != nil || result.Status != "enrolled" || result.DeviceID == "" {
		t.Fatal("first binding rejected the valid existing password", err)
	}
}
