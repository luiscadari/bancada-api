package legacyimport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luiscadari/bancada-api/internal/platform/config"
)

func TestRunDryRunWritesNothing(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	var out bytes.Buffer
	err := Run(context.Background(), config.Config{}, []string{"--dir", "testdata", "--report", report}, &out)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !strings.Contains(out.String(), "Simulação") {
		t.Fatalf("stdout = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(report, "report.json")); err != nil {
		t.Fatalf("report.json: %v", err)
	}
}

func TestRunApplyRequiresFlags(t *testing.T) {
	var out bytes.Buffer
	err := Run(context.Background(), config.Config{}, []string{"--dir", "testdata", "--apply"}, &out)
	if err == nil || !strings.Contains(err.Error(), "--account") {
		t.Fatalf("want an error naming --account, got %v", err)
	}
}
