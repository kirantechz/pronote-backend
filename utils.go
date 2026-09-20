package main

import (
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func generateJwtToken(UserID int, secret string) (string, error) {
	claims := jwt.MapClaims{
		"sub": strconv.Itoa(UserID),
		"exp": time.Now().Add(24 * time.Hour).Unix(),
		"iat": time.Now().Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(secret))
}
