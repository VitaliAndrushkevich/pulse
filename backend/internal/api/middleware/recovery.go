package middleware

import (
	"errors"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"syscall"

	"github.com/gin-gonic/gin"
)

// Recovery replaces gin.Recovery. gin's version dumps the raw request (request
// line with the path, plus headers) for broken pipes in every mode and for all
// panics in debug mode, which can leak heartbeat ping tokens, token query
// parameters and cookies. This version logs only the method, the sanitized
// path, the panic value and the stack.
func Recovery() gin.HandlerFunc {
	return RecoveryWithLogger(log.New(os.Stderr, "", log.LstdFlags))
}

// RecoveryWithLogger is Recovery with an explicit logger (used by tests).
func RecoveryWithLogger(logger *log.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			path := sanitizePath(c.Request.URL.RequestURI())
			if err, ok := rec.(error); ok && isBrokenConnection(err) {
				// The client is gone: nothing to write, no stack needed.
				logger.Printf("[Recovery] connection closed: %s %s: %v", c.Request.Method, path, err)
				_ = c.Error(err)
				c.Abort()
				return
			}
			logger.Printf("[Recovery] panic recovered: %s %s: %v\n%s", c.Request.Method, path, rec, debug.Stack())
			c.AbortWithStatus(http.StatusInternalServerError)
		}()
		c.Next()
	}
}

func isBrokenConnection(err error) bool {
	return errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, http.ErrAbortHandler)
}
