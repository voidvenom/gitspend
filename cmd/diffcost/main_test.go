package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/voidvenom/diffcost/internal/cli"
)

func TestRunAndExitCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		err      error
		wantCode int
		wantOut  string
	}{
		{
			name:     "nil error exits 0",
			err:      nil,
			wantCode: 0,
			wantOut:  "",
		},
		{
			name:     "generic error exits 1",
			err:      errors.New("boom"),
			wantCode: 1,
			wantOut:  "error: boom",
		},
		{
			name:     "wrapped cli.ExitError exits 2",
			err:      fmt.Errorf("guard failed: %w", &cli.ExitError{Code: 2, Err: errors.New("budget exceeded")}),
			wantCode: 2,
			wantOut:  "error: guard failed: budget exceeded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			code := run(func() error { return tt.err }, &buf)

			if code != tt.wantCode {
				t.Fatalf("run() code = %d, want %d", code, tt.wantCode)
			}

			if tt.wantOut == "" && buf.Len() != 0 {
				t.Fatalf("expected empty stderr, got %q", buf.String())
			}

			if tt.wantOut != "" && !strings.Contains(buf.String(), tt.wantOut) {
				t.Fatalf("stderr %q does not contain %q", buf.String(), tt.wantOut)
			}
		})
	}
}
