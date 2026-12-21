package runtimevars

import (
	"bytes"
	"strings"
	"testing"
)

func TestLogWriterRedactsKnownValues(t *testing.T) {
	ReplaceTyped(map[string]Value{"log_writer_test": {Value: "logger-private-832", Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	var output bytes.Buffer
	input := []byte("error logger-private-832\n")
	n, err := NewLogWriter(&output).Write(input)
	if err != nil || n != len(input) || strings.Contains(output.String(), "logger-private-832") {
		t.Fatal("log writer did not safely redact")
	}
}
