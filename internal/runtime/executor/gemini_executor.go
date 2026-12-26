// Package executor provides runtime execution capabilities for various AI service providers.
// It includes stateless executors that handle API requests, streaming responses,
// token counting, and authentication refresh for different AI service providers.
package executor

import (
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
)

const (
	// streamScannerBuffer is the buffer size for SSE stream scanning.
	streamScannerBuffer = helps.StreamScannerBuffer
)
