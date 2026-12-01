package db

import "testing"

func TestPrivacyIsScopedToAccountAndRemoteID(t *testing.T) {
	d, err := NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetPrivacy("account-a", "note", "remote-note", true); err != nil {
		t.Fatal(err)
	}
	if !d.Privacy("account-a", "note", "remote-note") || d.Privacy("account-b", "note", "remote-note") || d.Privacy("account-a", "notebook", "remote-note") {
		t.Fatal("privacy must be isolated by account and object kind")
	}
	if err := d.SetPrivacy("account-a", "note", "remote-note", false); err != nil {
		t.Fatal(err)
	}
	if d.Privacy("account-a", "note", "remote-note") {
		t.Fatal("privacy toggle was not persisted")
	}
}
