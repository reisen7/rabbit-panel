package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func TestValidateToken(t *testing.T) {
	secret := []byte("test-secret")
	const username = "alice"

	t.Run("valid token with exp", func(t *testing.T) {
		token, err := GenerateToken(username, false, secret)
		if err != nil {
			t.Fatalf("GenerateToken failed: %v", err)
		}
		claims, err := validateToken(token, secret)
		if err != nil {
			t.Fatalf("validateToken failed: %v", err)
		}
		if claims.Username != username || claims.NeedChangePassword {
			t.Fatalf("unexpected claims: %+v", claims)
		}
	})

	t.Run("expired token rejected", func(t *testing.T) {
		signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &JWTClaims{
			Username: username,
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
			},
		}).SignedString(secret)
		if err != nil {
			t.Fatalf("signing failed: %v", err)
		}
		claims, err := validateToken(signed, secret)
		if err == nil || claims != nil {
			t.Fatalf("expected expired error, got claims=%+v err=%v", claims, err)
		}
		if !errors.Is(err, jwt.ErrTokenExpired) {
			t.Fatalf("error = %v, want ErrTokenExpired", err)
		}
	})

	t.Run("missing exp rejected without panic", func(t *testing.T) {
		signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &JWTClaims{
			Username: username,
		}).SignedString(secret)
		if err != nil {
			t.Fatalf("signing failed: %v", err)
		}
		claims, err := validateToken(signed, secret)
		if err == nil || claims != nil {
			t.Fatalf("expected missing exp rejection, got claims=%+v err=%v", claims, err)
		}
		if !errors.Is(err, jwt.ErrTokenExpired) {
			t.Fatalf("error = %v, want ErrTokenExpired", err)
		}
	})

	t.Run("wrong secret rejected", func(t *testing.T) {
		token, err := GenerateToken(username, false, secret)
		if err != nil {
			t.Fatalf("GenerateToken failed: %v", err)
		}
		claims, err := validateToken(token, []byte("other-secret"))
		if err == nil || claims != nil {
			t.Fatalf("expected signature error, got claims=%+v err=%v", claims, err)
		}
	})

	t.Run("non-HMAC algorithm rejected", func(t *testing.T) {
		signed, err := jwt.NewWithClaims(jwt.SigningMethodNone, &JWTClaims{
			Username: username,
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
		}).SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatalf("signing none token failed: %v", err)
		}
		claims, err := validateToken(signed, secret)
		if err == nil || claims != nil {
			t.Fatalf("expected signature error for non-HMAC alg, got claims=%+v err=%v", claims, err)
		}
	})
}

func TestAuthVersionCheckRunsAfterSignatureBeforePasswordGate(t *testing.T) {
	secret := []byte("test-secret")
	engine := gin.New()
	calls := 0
	engine.Use(AuthMiddlewareWithVersionCheck(secret, func(username string, version int64) bool {
		calls++
		return username == "alice" && version == 3
	}, "/public"))
	engine.GET("/:path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		name, path string
		version    int64
		change     bool
		want       int
	}{
		{"legacy", "/private", 0, false, 401},
		{"stale", "/private", 2, true, 401},
		{"forced password change", "/private", 3, true, 403},
		{"current", "/private", 3, false, 204},
		{"public", "/public", 2, false, 204},
		{"invalid signature", "/private", 3, false, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := secret
			if tc.name == "invalid signature" {
				key = []byte("different")
			}
			token, err := GenerateTokenWithVersion("alice", tc.change, tc.version, key)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			engine.ServeHTTP(rec, req)
			if rec.Code != tc.want || tc.want == 401 && rec.Body.String() != `{"error":"token 无效或已过期"}` {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
	if calls != 4 {
		t.Fatalf("version checks = %d, want 4", calls)
	}
}
