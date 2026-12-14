package api

import (
	"fmt"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0", "1.0.0", 0},
		{"1.2.0", "1.1.9", 1},
		{"1.0.0", "1.1", -1},
		{"v2.0.0", "1.9.9", 1},
	} {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestServerVersionNotice(t *testing.T) {
	var major, minor, patch int
	if _, err := fmt.Sscanf(ClientVersion, "%d.%d.%d", &major, &minor, &patch); err != nil {
		t.Fatal(err)
	}
	newerClient := fmt.Sprintf("%d.%d.%d", major, minor, patch+1)
	if got := ServerVersionNotice(&ServerVersion{Server: "gemsnote", Version: RequiredAPIVersion, AppVersion: RequiredAPIVersion, MinVersion: RequiredAPIVersion}, nil); got != "" {
		t.Fatalf("compatible server notice = %q", got)
	}
	if got := ServerVersionNotice(&ServerVersion{Server: "gemsnote", Version: RequiredAPIVersion, MinVersion: newerClient}, nil); got != "clientUpgradeRequired" {
		t.Fatalf("minimum version notice = %q", got)
	}
	if got := ServerVersionNotice(&ServerVersion{Server: "gemsnote", Version: "1.0.0"}, nil); got != "serverUpgradeRequired" {
		t.Fatalf("server version notice = %q", got)
	}
	if got := ServerVersionNotice(nil, &SharedAPIError{Status: 404}); got != "serverMigrationRequired" {
		t.Fatalf("legacy server notice = %q", got)
	}
}
