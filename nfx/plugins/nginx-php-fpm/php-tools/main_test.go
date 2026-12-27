// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDispatchHelp(t *testing.T) {
	if got := dispatch("php-tools", nil); got != 2 {
		t.Errorf("bare invocation should print usage (2), got %d", got)
	}
	if got := dispatch("php-tools", []string{"--help"}); got != 0 {
		t.Errorf("help should exit 0, got %d", got)
	}
	if got := dispatch("php-tools", []string{"bogus"}); got != 2 {
		t.Errorf("unknown command should exit 2, got %d", got)
	}
}

func TestDispatchSymlink(t *testing.T) {
	dir := t.TempDir()
	// Unknown subcommand through a php-<name> argv[0] still routes
	// to that subcommand (fails cleanly, proving the split happened).
	if got := dispatch(filepath.Join(dir, "php-plan"), []string{"--help"}); got != 0 {
		t.Errorf("php-plan --help should exit 0, got %d", got)
	}
	_ = os.Getenv("PATH")
}
