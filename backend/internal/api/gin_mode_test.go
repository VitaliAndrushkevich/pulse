package api

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGinModeIsReleaseUnlessDev(t *testing.T) {
	if got := GinMode(false); got != gin.ReleaseMode {
		t.Fatalf("GinMode(false) = %q, want %q", got, gin.ReleaseMode)
	}
	if got := GinMode(true); got != gin.DebugMode {
		t.Fatalf("GinMode(true) = %q, want %q", got, gin.DebugMode)
	}
}

func TestGinModeIgnoresGinModeEnv(t *testing.T) {
	// GIN_MODE must not re-enable debug output in production.
	t.Setenv("GIN_MODE", gin.DebugMode)
	if got := GinMode(false); got != gin.ReleaseMode {
		t.Fatalf("GinMode(false) with GIN_MODE=debug = %q, want %q", got, gin.ReleaseMode)
	}
}
