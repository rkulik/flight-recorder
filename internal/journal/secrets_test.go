package journal

import (
	"testing"
)

func TestHideFormats(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"login with password=abc as admin":          "login with password=[hidden] as admin",
		`{"user":"admin","api_key":"abc"}`:          `{"user":"admin","api_key":[hidden]}`,
		"DB_PASSWORD: 'abc def' set":                "DB_PASSWORD: [hidden] set",
		"started with --token abc --quiet":          "started with --token [hidden] --quiet",
		"postgres://app:abc@db.example/shop":        "postgres://app:[hidden]@db.example/shop",
		"GET / Authorization: Bearer abc":           "GET / Authorization: [hidden]",
		"GET / Cookie: session=abc; theme=dark":     "GET / Cookie: [hidden]",
		"Set-Cookie: session=abc; Path=/; HttpOnly": "Set-Cookie: [hidden]",
		`{"cookie":"session=abc"}`:                  `{"cookie":[hidden]`,
		"session_cookie=abc":                        "session_cookie=[hidden]",
		"deleted 5 expired cookies: done":           "deleted 5 expired cookies: done",
		"Failed password for root from 192.0.2.7":   "Failed password for root from 192.0.2.7",
	} {
		if got := hideFormats(text); got != want {
			t.Errorf("%s: want %q, got %q", text, want, got)
		}
	}
}
