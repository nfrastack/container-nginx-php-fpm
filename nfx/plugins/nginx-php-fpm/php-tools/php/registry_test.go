// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

package php

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRegistry(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "modules.yaml")
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigureOverrideFallsBackToDefault(t *testing.T) {
	reg := writeRegistry(t, `
version: 1
core_modules: [mimemod]
full_modules: []
modules:
  mimemod:
    kind: bundled
    configure: "--with-mimemod=shared"
    configures:
      "<8.1": "--with-mimemod=shared,/compat"
    buildable: true
`)
	r, err := Load(reg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Resolve("mimemod", "8.6.0")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range p.Configure {
		if strings.Contains(c, "mimemod") {
			found = true
			if c != "--with-mimemod=shared" {
				t.Fatalf("got %q, want default", c)
			}
		}
	}
	if !found {
		t.Fatal("default configure flag dropped for non-matching version")
	}
	p, err = r.Resolve("mimemod", "8.0.3")
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, c := range p.Configure {
		if strings.Contains(c, "mimemod") {
			found = true
			if c != "--with-mimemod=shared,/compat" {
				t.Fatalf("got %q, want override", c)
			}
		}
	}
	if !found {
		t.Fatal("version override not applied for matching version")
	}
}

func TestResolveForDistroDeps(t *testing.T) {
	reg := writeRegistry(t, `
version: 1
core_modules: []
full_modules: []
modules:
  dual:
    kind: bundled
    configure: "--with-dual=shared"
    buildable: true
    build_deps_alpine: [dual-dev]
    build_deps_debian: [libdual-dev]
    run_deps_alpine: [dual-libs]
    run_deps_debian: [libdual1]
  alpineonly:
    kind: bundled
    configure: "--with-alpineonly=shared"
    buildable: true
    build_deps_alpine: [only-dev]
    run_deps_alpine: [only-libs]
`)
	r, err := Load(reg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Resolve("dual", "8.5.0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.BuildDeps, ",") != "dual-dev" || strings.Join(p.RunDeps, ",") != "dual-libs" {
		t.Fatalf("alpine resolve = build %v run %v", p.BuildDeps, p.RunDeps)
	}
	p, err = r.ResolveForDistro("dual", "8.5.0", "debian")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.BuildDeps, ",") != "libdual-dev" || strings.Join(p.RunDeps, ",") != "libdual1" {
		t.Fatalf("debian resolve = build %v run %v", p.BuildDeps, p.RunDeps)
	}
	p, err = r.ResolveForDistro("alpineonly", "8.5.0", "debian")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.BuildDeps, ",") != "only-dev" || strings.Join(p.RunDeps, ",") != "only-libs" {
		t.Fatalf("debian fallback = build %v run %v", p.BuildDeps, p.RunDeps)
	}
}

func TestResolvePECLVersionOverrides(t *testing.T) {
	reg := writeRegistry(t, `
version: 1
core_modules: []
full_modules: []
modules:
  apcu:
    kind: pecl
    pecl: apcu
    version: 5.1.28
    versions:
      ">=8.6": "5.2.0"
    buildable: true
  urlext:
    kind: pecl
    pecl: urlext
    version: 1.0
    versions:
      ">=8.6": "https://example.com/urlext-master.tar.gz"
    buildable: true
  newonly:
    kind: bundled
    configure: "--with-newonly=shared"
    php: ">=8.0"
    buildable: true
`)
	r, err := Load(reg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Resolve("apcu urlext", "8.5.13")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.PECL, " "); got != "apcu=apcu-5.1.28 urlext=urlext-1.0" {
		t.Fatalf("8.5 PECL = %s", got)
	}
	p, err = r.Resolve("apcu urlext", "8.6.0")
	if err != nil {
		t.Fatal(err)
	}
	want := "apcu=apcu-5.2.0 urlext=https://example.com/urlext-master.tar.gz"
	if got := strings.Join(p.PECL, " "); got != want {
		t.Fatalf("8.6 PECL = %s, want %s", got, want)
	}
	if _, err := r.Resolve("newonly", "7.4.33"); err == nil {
		t.Fatal("newonly on 7.4 should be rejected by php constraint")
	}
	names, err := r.List("7.4.33")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if n == "newonly" {
			t.Fatal("newonly must be filtered from 7.4 list")
		}
	}
}
