package authjwt

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
)

const secret = "0123456789abcdef0123456789abcdef"

func manager(t *testing.T) *Manager {
	t.Helper()
	m, err := New(secret, "auth", "api", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestIssueVerify(t *testing.T) {
	m := manager(t)
	tok, err := m.Issue("user-1", "a@b.c", "jti")
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Verify(tok)
	if err != nil || c.UserID() != "user-1" || c.Email != "a@b.c" {
		t.Fatalf("claims %+v err %v", c, err)
	}
}

func TestRejects(t *testing.T) {
	m := manager(t)
	good, _ := m.Issue("user-1", "", "")

	other, _ := New(strings.Repeat("x", 32), "auth", "api", time.Minute)
	forged, _ := other.Issue("user-1", "", "")

	wrongAud, _ := New(secret, "auth", "other", time.Minute)
	aud, _ := wrongAud.Issue("user-1", "", "")

	expired := manager(t)
	expired.now = func() time.Time { return time.Now().Add(-time.Hour) }
	old, _ := expired.Issue("user-1", "", "")

	none := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.RegisteredClaims{Subject: "user-1", Issuer: "auth", Audience: jwt.ClaimStrings{"api"}, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))})
	noneTok, _ := none.SignedString(jwt.UnsafeAllowNoneSignatureType)

	noSub, _ := m.Issue("", "", "")

	for name, tok := range map[string]string{"forged": forged, "audience": aud, "expired": old, "alg none": noneTok, "no subject": noSub, "garbage": "a.b.c", "tampered": good[:len(good)-2] + "xx"} {
		if _, err := m.Verify(tok); err == nil {
			t.Errorf("%s token accepted", name)
		}
	}
	if _, err := New("short", "a", "b", time.Minute); err == nil {
		t.Error("short secret accepted")
	}
}

func TestMiddleware(t *testing.T) {
	m := manager(t)
	app := httpx.New(httpx.Options{Service: "t"})
	app.Get("/", m.Middleware(), func(c fiber.Ctx) error {
		claims, _ := FromCtx(c)
		return c.SendString(claims.UserID())
	})
	tok, _ := m.Issue("user-9", "", "")
	for header, want := range map[string]int{"": 401, "Bearer": 401, "Basic abc": 401, "Bearer garbage": 401, "Bearer " + tok: 200, "bearer " + tok: 200} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Errorf("header %q: status %d, want %d", header, res.StatusCode, want)
		}
	}
}
