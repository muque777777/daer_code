package main

import "testing"

func TestAdminAdvertiseAddr(t *testing.T) {
	t.Setenv("DAER_ADMIN_ADDR", "0.0.0.0:8082")
	t.Setenv("DAER_ADMIN_ADVERTISE_ADDR", "10.0.1.11:18100")
	if got := adminAdvertiseAddr(); got != "10.0.1.11:18100" {
		t.Fatalf("advertise address = %q", got)
	}

	t.Setenv("DAER_ADMIN_ADVERTISE_ADDR", "")
	if got := adminAdvertiseAddr(); got != "0.0.0.0:8082" {
		t.Fatalf("fallback address = %q", got)
	}
}
