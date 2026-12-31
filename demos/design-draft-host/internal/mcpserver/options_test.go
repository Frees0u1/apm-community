package mcpserver

import (
	"testing"
	"time"
)

// An idle session must time out, and the body limit must fit a large inline
// revision. The SDK defaults are no timeout and 4 MiB.
func TestStreamOptions(t *testing.T) {
	if streamOptions.DisableLocalhostProtection {
		t.Error("the DNS-rebinding protection of the SDK is off")
	}
	if streamOptions.SessionTimeout != 30*time.Minute {
		t.Errorf("SessionTimeout = %v, want 30m", streamOptions.SessionTimeout)
	}
	if streamOptions.MaxRequestBodyBytes != MaxRequestBytes || MaxRequestBytes < 60<<20 {
		t.Errorf("MaxRequestBodyBytes = %d, want %d (above 60 MiB)", streamOptions.MaxRequestBodyBytes, MaxRequestBytes)
	}
}
