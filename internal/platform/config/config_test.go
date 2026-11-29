package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) LookupFunc {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestDefaultsAndValues(t *testing.T) {
	r := New(env(map[string]string{
		"HTTP_ADDR":        ":9000",
		"SHUTDOWN_TIMEOUT": "3s",
		"LIST":             " a, ,b ",
		"UP":               "http://auth:8081/",
	}))
	c := ReadCommon(r, "auth", ":8081")
	if c.HTTPAddr != ":9000" || c.ShutdownTimeout != 3*time.Second || c.Env != "development" {
		t.Fatalf("unexpected common config: %+v", c)
	}
	if got := r.List("LIST", nil); strings.Join(got, "|") != "a|b" {
		t.Fatalf("list = %q", got)
	}
	if got := r.URL("UP", ""); got != "http://auth:8081" {
		t.Fatalf("url = %q", got)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestCollectsEveryError(t *testing.T) {
	r := New(env(map[string]string{
		"APP_ENV":   "staging",
		"JWT":       "short",
		"PORT_NUM":  "70000",
		"TIMEOUT":   "-1s",
		"FLAG":      "maybe",
		"UPSTREAM":  "http://user:pass@auth:8081",
		"UPSTREAM2": "ftp://auth",
	}))
	ReadCommon(r, "auth", ":8081")
	r.Secret("JWT", 32)
	r.Required("MISSING")
	r.Int("PORT_NUM", 1, 1, 65535)
	r.Duration("TIMEOUT", time.Second)
	r.Bool("FLAG", false)
	r.URL("UPSTREAM", "")
	r.URL("UPSTREAM2", "")
	err := r.Err()
	if err == nil {
		t.Fatal("expected errors")
	}
	msg := err.Error()
	for _, key := range []string{"APP_ENV", "JWT", "MISSING", "PORT_NUM", "TIMEOUT", "FLAG", "UPSTREAM:", "UPSTREAM2"} {
		if !strings.Contains(msg, key) {
			t.Errorf("error does not mention %s: %s", key, msg)
		}
	}
	if strings.Contains(msg, "short") || strings.Contains(msg, "pass") {
		t.Fatalf("error leaks a secret value: %s", msg)
	}
}
