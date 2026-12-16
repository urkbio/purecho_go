package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

func RandomPassword() (string, error) {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return hex.EncodeToString(b), nil
}
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, e := rand.Read(salt); e != nil {
		return "", e
	}
	saltText := hex.EncodeToString(salt)
	sum, e := scrypt.Key([]byte(password), []byte(saltText), 1<<15, 8, 1, 64)
	if e != nil {
		return "", e
	}
	return "scrypt:32768:8:1$" + saltText + "$" + hex.EncodeToString(sum), nil
}
func VerifyPassword(encoded, password string) bool {
	if len(encoded) > 512 {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 3 {
		return false
	}
	var actual []byte
	var err error
	want, err := hex.DecodeString(parts[2])
	if err != nil || len(want) == 0 || len(want) > 64 {
		return false
	}
	if strings.HasPrefix(parts[0], "scrypt:") {
		p := strings.Split(parts[0], ":")
		if len(p) != 4 {
			return false
		}
		n, e1 := strconv.Atoi(p[1])
		r, e2 := strconv.Atoi(p[2])
		parallel, e3 := strconv.Atoi(p[3])
		if e1 != nil || e2 != nil || e3 != nil ||
			n < 2 || n > 1<<18 || r < 1 || r > 32 || parallel < 1 || parallel > 16 ||
			int64(n)*int64(r) > 1<<20 || int64(n)*int64(r)*int64(parallel) > 1<<21 {
			return false
		}
		actual, err = scrypt.Key([]byte(password), []byte(parts[1]), n, r, parallel, len(want))
	} else if strings.HasPrefix(parts[0], "pbkdf2:") {
		p := strings.Split(parts[0], ":")
		if len(p) < 2 || len(p) > 3 || p[1] != "sha256" {
			return false
		}
		iterations := 600000
		if len(p) > 2 {
			iterations, err = strconv.Atoi(p[2])
			if err != nil {
				return false
			}
		}
		if iterations < 1 || iterations > 2_000_000 {
			return false
		}
		actual = pbkdf2SHA256([]byte(password), []byte(parts[1]), iterations, len(want))
	} else {
		return false
	}
	return err == nil && subtle.ConstantTimeCompare(actual, want) == 1
}
func pbkdf2SHA256(password, salt []byte, iter, length int) []byte {
	out := make([]byte, 0, length)
	for block := uint32(1); len(out) < length; block++ {
		msg := append(append([]byte{}, salt...), byte(block>>24), byte(block>>16), byte(block>>8), byte(block))
		u := hmacSHA256(password, msg)
		t := append([]byte{}, u...)
		for i := 1; i < iter; i++ {
			u = hmacSHA256(password, u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:length]
}
func hmacSHA256(key, msg []byte) []byte { return hmacSum(key, msg) }
