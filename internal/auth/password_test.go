package auth

import "testing"

func TestWerkzeugPasswordFormats(t *testing.T) {
	if !VerifyPassword("pbkdf2:sha256:1$salt$120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b", "password") {
		t.Fatal("failed to verify PBKDF2 password hash")
	}
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, "correct horse battery staple") {
		t.Fatal("failed to verify generated scrypt hash")
	}
	if VerifyPassword(hash, "wrong") {
		t.Fatal("accepted incorrect password")
	}
}
