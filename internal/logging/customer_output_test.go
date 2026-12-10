// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package logging

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const customerMarker = "customer-secret-traceback"

func TestCustomerOutputNeverReachesHandlerOutput(t *testing.T) {
	marked := CustomerOutput(errors.New("running tool: exit 1: " + customerMarker))
	cases := map[string]func(*slog.Logger){
		"direct":  func(l *slog.Logger) { l.Warn("failed", "error", marked) },
		"wrapped": func(l *slog.Logger) { l.Warn("failed", "error", fmt.Errorf("discovery: %w", marked)) },
		"with":    func(l *slog.Logger) { l.With("error", marked).Warn("failed") },
		"group":   func(l *slog.Logger) { l.WithGroup("tool").Warn("failed", "error", marked) },
	}
	for _, format := range []string{"json", "text"} {
		for name, logIt := range cases {
			t.Run(format+"/"+name, func(t *testing.T) {
				var buf bytes.Buffer
				logIt(slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, format)))
				out := buf.String()
				if strings.Contains(out, customerMarker) {
					t.Fatalf("customer text reached the log: %s", out)
				}
				if !strings.Contains(out, "customerOutput") || !strings.Contains(out, "errorLen") {
					t.Fatalf("masked attr missing its length: %s", out)
				}
			})
		}
	}
}

func TestCustomerOutputKeepsTextForCallers(t *testing.T) {
	err := fmt.Errorf("discovery: %w", CustomerOutput(errors.New(customerMarker)))
	if !strings.Contains(err.Error(), customerMarker) {
		t.Fatalf("Error() lost the text the owner-facing paths need: %q", err.Error())
	}
	if CustomerOutput(nil) != nil {
		t.Fatal("CustomerOutput(nil) should stay nil")
	}
}

func TestUnmarkedErrorLogsInFull(t *testing.T) {
	var buf bytes.Buffer
	slog.New(NewHandler(&buf, nil, "json")).Warn("failed", "error", errors.New("our own failure"))
	if !strings.Contains(buf.String(), "our own failure") {
		t.Fatalf("unmarked error was masked: %s", buf.String())
	}
}
