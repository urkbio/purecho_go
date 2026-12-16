package store

import "testing"

func TestSetPasswordReplacesExistingAdminPassword(t *testing.T) {
	db, err := Open(t.TempDir() + "/blog.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.EnsureAdmin(); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPassword("old-password"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPassword("new-password"); err != nil {
		t.Fatal(err)
	}
	if db.CheckPassword("old-password") {
		t.Fatal("old password still works after reset")
	}
	if !db.CheckPassword("new-password") {
		t.Fatal("new password does not work after reset")
	}
}
