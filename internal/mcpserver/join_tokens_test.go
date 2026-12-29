package mcpserver

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestJoinTokensWithholdsTokenShapedID(t *testing.T) {
	tokenID := "ghp_a1B2c3D4e5F6a1B2c3D4e5F6a1B2c3D4e5F6"
	got := joinTokens([]string{"abc123def456", tokenID})
	if strings.Contains(got, tokenID) || strings.Contains(got, tokenID[:8]) {
		t.Fatalf("joinTokens leaked token-shaped id: %s", got)
	}
	placeholder, withheld := memory.TokenGuardPlaceholder("id", tokenID)
	if !withheld {
		t.Fatal("test token not recognized by guard")
	}
	if !strings.Contains(got, placeholder) {
		t.Fatalf("joinTokens missing guarded placeholder: %s", got)
	}
	if !strings.Contains(got, memory.GuardedToken("id", "abc123def456")) {
		t.Fatalf("joinTokens changed ordinary id rendering: %s", got)
	}
}
