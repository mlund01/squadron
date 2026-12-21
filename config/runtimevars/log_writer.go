package runtimevars

import (
	"io"
)

// NewLogWriter protects complete log records written by the standard logger.
// It is defense in depth for known exact values, not arbitrary encodings.
func NewLogWriter(destination io.Writer) io.Writer { return &logWriter{destination: destination} }

type logWriter struct{ destination io.Writer }

func (w *logWriter) Write(data []byte) (int, error) {
	redacted := []byte(Redact(string(data)))
	n, err := w.destination.Write(redacted)
	if err != nil {
		return 0, err
	}
	if n != len(redacted) {
		return 0, io.ErrShortWrite
	}
	return len(data), nil
}
