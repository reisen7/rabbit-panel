package middleware

import (
	"errors"
	"testing"
	"time"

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
