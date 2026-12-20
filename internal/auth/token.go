package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Role is ordered: each includes the permissions of the ones below it.
type Role int

const (
	RoleViewer Role = iota + 1
	RoleDeveloper
	RoleOperator
	RoleAdmin
)

var roleNames = map[Role]string{RoleViewer: "viewer", RoleDeveloper: "developer", RoleOperator: "operator", RoleAdmin: "admin"}

func (r Role) String() string { return roleNames[r] }

// ParseRole is the inverse of String.
func ParseRole(s string) (Role, error) {
	for r, n := range roleNames {
		if n == s {
			return r, nil
		}
	}
	return 0, fmt.Errorf("auth: unknown role %q", s)
}

// AtLeast reports whether r satisfies the required role.
func (r Role) AtLeast(required Role) bool { return r >= required }

// AccessTTL keeps access tokens short-lived; a rotating refresh cookie renews them.
const AccessTTL = 15 * time.Minute

const issuer = "kairos"

// Claims are the access-token claims. The tenant comes from here (or from an
// API key), never from a request field.
type Claims struct {
	TenantID string `json:"tid"`
	Role     string `json:"role"`
	jwt.RegisteredClaims
}

// Signer issues and verifies HS256 access tokens.
type Signer struct{ key []byte }

// NewSigner requires at least 32 bytes of key material (JWT_SIGNING_KEY).
func NewSigner(key []byte) (*Signer, error) {
	if len(key) < 32 {
		return nil, errors.New("auth: JWT signing key must be at least 32 bytes")
	}
	return &Signer{key: key}, nil
}

// Issue creates an access token.
func (s *Signer) Issue(userID, tenantID string, role Role, now time.Time) (string, time.Time, error) {
	exp := now.Add(AccessTTL)
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{
		TenantID: tenantID,
		Role:     role.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			Issuer:    issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	})
	signed, err := tok.SignedString(s.key)
	return signed, exp, err
}

// Parse verifies a token. The algorithm is pinned to HS256 so a token
// claiming "alg": "none" or an asymmetric algorithm is rejected.
func (s *Signer) Parse(token string, now time.Time) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return s.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)
	if err != nil {
		return nil, fmt.Errorf("auth: invalid token: %w", err)
	}
	if c.Subject == "" || c.TenantID == "" {
		return nil, errors.New("auth: token missing subject or tenant")
	}
	if _, err := ParseRole(c.Role); err != nil {
		return nil, err
	}
	return &c, nil
}
