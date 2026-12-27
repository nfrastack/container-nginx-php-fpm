// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeExtRunner struct {
	calls   []string
	outputs map[string][]byte
	fail    map[string]bool
}

func (f *fakeExtRunner) record(dir, name string, args ...string) {
	f.calls = append(f.calls, strings.TrimSpace(dir+"|"+name+" "+strings.Join(args, " ")))
}

func (f *fakeExtRunner) Output(dir, name string, args ...string) ([]byte, error) {
	f.record(dir, name, args...)
	key := name + " " + strings.Join(args, " ")
	if f.fail[key] {
		return nil, fmt.Errorf("forced failure: %s", key)
	}
	if out, ok := f.outputs[key]; ok {
		return out, nil
	}
	if out, ok := f.outputs[name]; ok {
		return out, nil
	}
	return nil, fmt.Errorf("no fake output for %s", key)
}

func (f *fakeExtRunner) Run(dir, name string, args ...string) error {
	f.record(dir, name, args...)
	key := name + " " + strings.Join(args, " ")
	if f.fail[key] || f.fail[name] {
		return fmt.Errorf("forced failure: %s", key)
	}
	return nil
}

func (f *fakeExtRunner) RunQuiet(dir, name string, args ...string) error {
	return f.Run(dir, name, args...)
}

func (f *fakeExtRunner) RunDiscardStdout(dir, name string, args ...string) error {
	return f.Run(dir, name, args...)
}

func (f *fakeExtRunner) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, prefix) {
			return true
		}
	}
	return false
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func newTestExtConfig(t *testing.T) (*extConfig, *fakeExtRunner, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	available := filepath.Join(root, "conf.available")
	confD := filepath.Join(root, "conf.d")
	if err := os.MkdirAll(confD, 0755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeExtRunner{
		outputs: map[string][]byte{},
		fail:    map[string]bool{},
	}
	out := &bytes.Buffer{}
	cfg := &extConfig{
		OS:                "alpine",
		PHPVersion:        "8.5.13",
		PHPBase:           "8.5",
		PHPMajor:          "8",
		Prefix:            root + "/",
		ModulesAvailable:  available,
		RegistryPath:      filepath.Join(root, "modules.yaml"),
		PHPSourceDir:      filepath.Join(root, "php-src"),
		PHPTarball:        filepath.Join(root, "php.tar.gz"),
		ExtensionsRoot:    filepath.Join(root, "extensions"),
		PHPConfigPath:     "php-config",
		BuildSessionNonce: "deadbeef",
		Env:               map[string]string{},
		Runner:            runner,
		Out:               out,
		Err:               &bytes.Buffer{},
	}
	return cfg, runner, out
}

func TestEnabledModulesAndOpenSSLGate(t *testing.T) {
	cfg, _, _ := newTestExtConfig(t)
	cfg.Env = map[string]string{
		"PHP_MODULE_ENABLE_REDIS":              "TRUE",
		"PHP_MODULE_ENABLE_ZIP":                "true",
		"PHP_MODULE_ENABLE_GD":                 "FALSE",
		"PHP_MODULE_ENABLE_OPENSSL":            "TRUE",
		"PHP_MODULE_ENABLE_SOME_LONG_MODULE_X": "TrUe",
	}
	if got := strings.Join(cfg.enabledModules(), ","); got != "redis,some_long_module_x,zip" {
		t.Fatalf("openssl should be dropped while unbuilt, got %s", got)
	}
	writeTestFile(t, filepath.Join(cfg.ModulesAvailable, "openssl.ini"), "extension=openssl.so\n")
	if got := strings.Join(cfg.enabledModules(), ","); got != "openssl,redis,some_long_module_x,zip" {
		t.Fatalf("openssl should appear once built, got %s", got)
	}
}

func TestAlpineEnableDisableNamed(t *testing.T) {
	cfg, runner, out := newTestExtConfig(t)
	extDir := t.TempDir()
	cfg.ExtensionDir = extDir
	cfg.extensionDirLoaded = true
	writeTestFile(t, filepath.Join(extDir, "redis.so"), "")
	writeTestFile(t, filepath.Join(cfg.ModulesAvailable, "redis.ini"), ";priority=20\nextension=redis.so\n")

	if err := cfg.enableModule("redis"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg.Prefix, "conf.d", "20-redis.ini")
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("expected priority symlink: %v", err)
	}
	if target != filepath.Join(cfg.ModulesAvailable, "redis.ini") {
		t.Fatalf("bad symlink target %q", target)
	}
	if err := cfg.disableModule("redis"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); !os.IsNotExist(err) {
		t.Fatalf("link should be removed, stat err=%v", err)
	}
	_ = runner
	_ = out
}

func TestBuiltinOpcacheToggle(t *testing.T) {
	cfg, _, out := newTestExtConfig(t)
	override := filepath.Join(cfg.Prefix, "conf.d", "99-php-ext-override.ini")
	writeTestFile(t, override, "memory_limit=128M\nopcache.enable=0\n")
	writeTestFile(t, filepath.Join(cfg.ModulesAvailable, "opcache.ini"), ";priority=10\n")

	if err := cfg.enableModule("opcache"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(override)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "memory_limit=128M\nopcache.enable=1\n" {
		t.Fatalf("unexpected override:\n%s", data)
	}
	if !strings.Contains(out.String(), "enabled builtin module opcache") {
		t.Fatalf("missing enable message in %q", out.String())
	}
	if err := cfg.disableModule("opcache"); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(override)
	if string(data) != "memory_limit=128M\nopcache.enable=0\n" {
		t.Fatalf("unexpected override after disable:\n%s", data)
	}
}

func TestNamedMissingModule(t *testing.T) {
	cfg, _, _ := newTestExtConfig(t)
	if err := cfg.enableModule("missing"); err == nil {
		t.Fatal("enabling a missing module should fail")
	}
	if err := cfg.disableModule("missing"); err != nil {
		t.Fatalf("disabling a missing module is a warning in the shell original: %v", err)
	}
}

func TestListAndInfo(t *testing.T) {
	cfg, _, out := newTestExtConfig(t)
	cfg.Env = map[string]string{"PHP_MODULE_ENABLE_REDIS": "TRUE", "PHP_MODULE_ENABLE_GHOST": "TRUE"}
	writeTestFile(t, filepath.Join(cfg.ModulesAvailable, "redis.ini"), ";priority=20\n")
	writeTestFile(t, filepath.Join(cfg.ModulesAvailable, "zip.ini"), ";priority=20\n")

	if err := cfg.listModules("all"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.listModules("core"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.listModules("optional"); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"redis", "zip", "** ERROR: 'ghost' module enabled but doesn't exist"} {
		if !strings.Contains(s, want) {
			t.Fatalf("list output missing %q:\n%s", want, s)
		}
	}
	out.Reset()
	if err := cfg.info("base_alt"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "85\n" {
		t.Fatalf("base_alt = %q, want 85", out.String())
	}
}

func TestPrepareAlpine(t *testing.T) {
	cfg, _, _ := newTestExtConfig(t)
	confD := filepath.Join(cfg.Prefix, "conf.d")
	writeTestFile(t, filepath.Join(confD, "99-foo.ini"), "extension=foo.so\n")
	writeTestFile(t, filepath.Join(confD, "20-bar.ini"), "extension=bar.so\n")
	// Symlinks are left alone.
	_ = os.Symlink(filepath.Join(confD, "99-foo.ini"), filepath.Join(confD, "30-link.ini"))

	if err := cfg.prepare(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"foo.ini", "bar.ini"} {
		data, err := os.ReadFile(filepath.Join(cfg.ModulesAvailable, want))
		if err != nil {
			t.Fatalf("expected prepared %s: %v", want, err)
		}
		if !strings.Contains(string(data), ";priority=") {
			t.Fatalf("prepared %s has no priority:\n%s", want, data)
		}
	}
}

func TestInstallBundledModule(t *testing.T) {
	cfg, runner, out := newTestExtConfig(t)
	extDir := t.TempDir()
	cfg.ExtensionDir = extDir
	cfg.extensionDirLoaded = true
	writeTestFile(t, filepath.Join(extDir, "testmod.so"), "")
	writeTestFile(t, filepath.Join(cfg.ExtensionsRoot, "testmod.so"), "")
	writeTestFile(t, filepath.Join(cfg.PHPSourceDir, "ext", "testmod", "config.m4"), "")
	writeTestFile(t, cfg.RegistryPath, `
version: 1
core_modules: []
full_modules: []
modules:
  testmod:
    kind: bundled
    configure: "--with-testmod=shared"
    buildable: true
    build_deps_alpine: [testmod-dev]
    run_deps_alpine: [testmod-libs]
`)
	runner.outputs["nproc"] = []byte("4\n")

	if err := cfg.installModules([]string{"testmod"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"nfx package update",
		"nfx package install --virtual .php-modules-php-fpm-build-deadbeef",
		"phpize",
		"./configure --with-php-config=php-config --with-testmod",
		"make -j4",
		"nfx package remove .php-modules-php-fpm-build-deadbeef",
		"nfx package install testmod-libs",
		"nfx package cleanup",
	} {
		if !runner.called(want) {
			t.Fatalf("runner calls missing %q:\n%s", want, strings.Join(runner.calls, "\n"))
		}
	}
	ini, err := os.ReadFile(filepath.Join(cfg.ModulesAvailable, "testmod.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if string(ini) != ";priority=20\nextension=testmod.so\n" {
		t.Fatalf("bad generated ini:\n%s", ini)
	}
	if _, err := os.Readlink(filepath.Join(cfg.Prefix, "conf.d", "20-testmod.ini")); err != nil {
		t.Fatalf("installed module was not enabled: %v", err)
	}
	if !strings.Contains(out.String(), "built 1 bundled and 0 PECL") {
		t.Fatalf("missing summary in %q", out.String())
	}
}

func TestInstallNeedsModule(t *testing.T) {
	cfg, _, _ := newTestExtConfig(t)
	if err := cfg.installModules(nil); err == nil {
		t.Fatal("install with no modules should fail")
	}
}

func TestDispatchExtSymlinkHelp(t *testing.T) {
	if got := dispatch("php-ext", []string{"--help"}); got != 0 {
		t.Fatalf("php-ext --help should exit 0, got %d", got)
	}
	if got := dispatch("php-tools", []string{"ext", "--help"}); got != 0 {
		t.Fatalf("php-tools ext --help should exit 0, got %d", got)
	}
}

func TestDebianEnableDisableNative(t *testing.T) {
	cfg, runner, _ := newTestExtConfig(t)
	cfg.OS = "debian"
	writeTestFile(t, filepath.Join(cfg.ModulesAvailable, "redis.ini"), ";priority=20\nextension=redis.so\n")
	extDir := t.TempDir()
	cfg.ExtensionDir = extDir
	cfg.extensionDirLoaded = true
	writeTestFile(t, filepath.Join(extDir, "redis.so"), "")

	if err := cfg.enableModule("redis"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg.Prefix, "conf.d", "20-redis.ini")
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("expected link: %v", err)
	}
	if target != filepath.Join(cfg.ModulesAvailable, "redis.ini") {
		t.Fatalf("bad target %q", target)
	}
	if err := cfg.disableModule("redis"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); !os.IsNotExist(err) {
		t.Fatal("link should be removed")
	}
	// Hardening strips /bin/sh, so no shell-script helpers may be invoked.
	for _, call := range runner.calls {
		if strings.Contains(call, "phpenmod") || strings.Contains(call, "phpdismod") {
			t.Fatalf("must not shell out to phpenmod/phpdismod, got call %q", call)
		}
	}
}

func TestApplyBuildEnvOrder(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "build.log"),
		"2026-01-01 00:00:00 GMT | IMAGE: nfrastack/base alpine_3.25 |  | url\n"+
			"2026-01-01 00:00:00 GMT | IMAGE: nfrastack/laravel alpine_3.25 |  | url\n")
	writeTestFile(t, filepath.Join(root, "nfrastack_base", "env", "20-php-fpm", "nfrastack_base"),
		"PHP_MODULE_ENABLE_LDAP='FALSE'\nPHP_MODULE_ENABLE_PDO='TRUE'\n")
	writeTestFile(t, filepath.Join(root, "nfrastack_laravel", "env", "20-php-fpm", "nfrastack_laravel"),
		"PHP_MODULE_ENABLE_LDAP='TRUE'\nPHP_MODULE_ENABLE_ZIP='TRUE'\n")
	env := map[string]string{}
	applyBuildEnv(root, env)
	if env["PHP_MODULE_ENABLE_LDAP"] != "TRUE" {
		t.Fatalf("child image must override parent env, got %q", env["PHP_MODULE_ENABLE_LDAP"])
	}
	if env["PHP_MODULE_ENABLE_PDO"] != "TRUE" || env["PHP_MODULE_ENABLE_ZIP"] != "TRUE" {
		t.Fatalf("missing inherited/parent env: %#v", env)
	}
}

func TestInstallCoreUsesEnabledModules(t *testing.T) {
	cfg, runner, out := newTestExtConfig(t)
	extDir := t.TempDir()
	cfg.ExtensionDir = extDir
	cfg.extensionDirLoaded = true
	writeTestFile(t, filepath.Join(extDir, "testmod.so"), "")
	writeTestFile(t, filepath.Join(cfg.ExtensionsRoot, "testmod.so"), "")
	writeTestFile(t, filepath.Join(cfg.PHPSourceDir, "ext", "testmod", "config.m4"), "")
	cfg.Env = map[string]string{
		"PHP_MODULE_ENABLE_LOADED":  "TRUE",
		"PHP_MODULE_ENABLE_TESTMOD": "TRUE",
		"PHP_MODULE_ENABLE_OTHER":   "FALSE",
	}
	writeTestFile(t, cfg.RegistryPath, `
version: 1
core_modules: []
full_modules: []
modules:
  loaded:
    kind: bundled
    configure: "--enable-loaded=shared"
    buildable: true
  testmod:
    kind: bundled
    configure: "--with-testmod=shared"
    buildable: true
`)
	runner.outputs["php -m"] = []byte("PHP Modules\nCore\nloaded\n")
	runner.outputs["nproc"] = []byte("4\n")

	if err := cfg.installModules([]string{"core"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "built 1 bundled") {
		t.Fatalf("expected only testmod built in %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(cfg.ModulesAvailable, "testmod.ini")); err != nil {
		t.Fatalf("testmod was not enabled: %v", err)
	}
}

func TestInstallBundledModuleDebian(t *testing.T) {
	cfg, runner, out := newTestExtConfig(t)
	cfg.OS = "debian"
	cfg.PHPizePath = ""
	cfg.PeclPath = ""
	extDir := t.TempDir()
	cfg.ExtensionDir = extDir
	cfg.extensionDirLoaded = true
	writeTestFile(t, filepath.Join(extDir, "testmod.so"), "")
	writeTestFile(t, filepath.Join(cfg.ExtensionsRoot, "testmod.so"), "")
	writeTestFile(t, filepath.Join(cfg.PHPSourceDir, "ext", "testmod", "config.m4"), "")
	writeTestFile(t, cfg.RegistryPath, `
version: 1
core_modules: []
full_modules: []
modules:
  testmod:
    kind: bundled
    configure: "--with-testmod=shared"
    buildable: true
    build_deps_alpine: [testmod-dev]
    build_deps_debian: [libtestmod-dev]
    run_deps_alpine: [testmod-libs]
    run_deps_debian: [libtestmod1]
`)
	runner.outputs["nproc"] = []byte("4\n")

	if err := cfg.installModules([]string{"testmod"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"nfx package install build-essential",
		"php-dev",
		"libtestmod-dev",
		"nfx package remove",
		"nfx package install libtestmod1",
	} {
		if !runner.called(want) {
			t.Fatalf("runner calls missing %q:\n%s", want, strings.Join(runner.calls, "\n"))
		}
	}
	for _, unwanted := range []string{"--virtual", "build-base"} {
		if runner.called(unwanted) {
			t.Fatalf("debian install must not use %q:\n%s", unwanted, strings.Join(runner.calls, "\n"))
		}
	}
	if !strings.Contains(out.String(), "built 1 bundled and 0 PECL") {
		t.Fatalf("missing summary in %q", out.String())
	}
}
