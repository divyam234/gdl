package compat

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/divyam234/gdl/engine"
)

// Standard aria2c exit codes.
const (
	ExitOK                 = 0
	ExitUnknown            = 1
	ExitTimeout            = 2
	ExitNotFound           = 3
	ExitMaxFileNotFound    = 4
	ExitLowestSpeed        = 5
	ExitNetwork            = 6
	ExitUnfinished         = 7
	ExitResumeUnsupported  = 8
	ExitNoDiskSpace        = 9
	ExitFileExists         = 13
	ExitNameResolution     = 19
	ExitHTTPResponse       = 22
	ExitHTTPAuth           = 24
	ExitOptionError        = 28
	ExitChecksumFailed     = 32
)

// ExitCode maps a gdl/engine error to its corresponding aria2c exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	if errors.Is(err, engine.ErrTorrentUnsupported) {
		return ExitOptionError
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ExitTimeout
	}
	if errors.Is(err, context.Canceled) {
		return ExitUnfinished
	}

	var statusErr *engine.HTTPStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.StatusCode {
		case http.StatusNotFound:
			return ExitNotFound
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusProxyAuthRequired:
			return ExitHTTPAuth
		default:
			return ExitHTTPResponse
		}
	}

	if errors.Is(err, syscall.ENOSPC) {
		return ExitNoDiskSpace
	}
	if errors.Is(err, os.ErrExist) {
		return ExitFileExists
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return ExitNameResolution
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return ExitTimeout
		}
		return ExitNetwork
	}

	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "checksum mismatch"):
		return ExitChecksumFailed
	case strings.Contains(msg, "lowest-speed-limit"):
		return ExitLowestSpeed
	case strings.Contains(msg, "unknown option"), strings.Contains(msg, "invalid"), strings.Contains(msg, "requires a value"):
		return ExitOptionError
	}
	return ExitUnknown
}
