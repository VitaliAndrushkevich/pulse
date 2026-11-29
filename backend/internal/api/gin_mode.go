package api

import "github.com/gin-gonic/gin"

// GinMode returns the gin mode for the server. Release is the default so a
// production instance never prints the debug route table or, on a recovered
// panic, the raw request line (which can carry a heartbeat ping token).
// Debug output is enabled only in dev mode (PULSE_DEV=true); GIN_MODE is
// deliberately ignored so it cannot re-enable debug output in production.
func GinMode(dev bool) string {
	if dev {
		return gin.DebugMode
	}
	return gin.ReleaseMode
}
