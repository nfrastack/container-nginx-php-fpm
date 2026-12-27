// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nfrastack/container-nginx-php-fpm/nfx/plugins/nginx-php-fpm/php-tools/php"
)

type extRunner interface {
	Output(dir, name string, args ...string) ([]byte, error)
	Run(dir, name string, args ...string) error
	RunQuiet(dir, name string, args ...string) error
	RunDiscardStdout(dir, name string, args ...string) error
}

type osExtRunner struct {
	stdout io.Writer
	stderr io.Writer
}

func (r osExtRunner) command(dir, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("")
	return cmd
}

func (r osExtRunner) Output(dir, name string, args ...string) ([]byte, error) {
	cmd := r.command(dir, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && stderr.Len() > 0 {
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, err
}

func (r osExtRunner) Run(dir, name string, args ...string) error {
	cmd := r.command(dir, name, args...)
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	return cmd.Run()
}

func (r osExtRunner) RunQuiet(dir, name string, args ...string) error {
	cmd := r.command(dir, name, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func (r osExtRunner) RunDiscardStdout(dir, name string, args ...string) error {
	cmd := r.command(dir, name, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = r.stderr
	return cmd.Run()
}

type extConfig struct {
	OS                string
	PHPVersion        string
	PHPBase           string
	PHPMajor          string
	Prefix            string
	ModulesAvailable  string
	ExtensionDir      string
	ExtensionsRoot    string
	RegistryPath      string
	PHPSourceDir      string
	PHPTarball        string
	PHPConfigPath     string
	PHPizePath        string
	PeclPath          string
	BuildSessionNonce string
	RestartFPM        bool
	Verbose           bool

	Env    map[string]string
	Runner extRunner
	Out    io.Writer
	Err    io.Writer

	extensionDirLoaded bool
}

func loadExtConfig() (*extConfig, error) {
	runner := osExtRunner{stdout: os.Stdout, stderr: os.Stderr}
	versionBytes, err := runner.Output("", "php", "-v")
	if err != nil {
		return nil, fmt.Errorf("cannot determine PHP version: %w", err)
	}
	version := parsePHPVersion(string(versionBytes))
	if version == "" {
		return nil, fmt.Errorf("cannot determine PHP version from `php -v` output")
	}
	base := version
	if len(base) > 3 {
		base = base[:3]
	}
	major := base
	if i := strings.IndexByte(major, '.'); i >= 0 {
		major = major[:i]
	}

	osID := ""
	if data, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "ID=") {
				osID = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "ID=")), `"'`)
				break
			}
		}
	}

	var prefix, available string
	switch osID {
	case "alpine", "debian":
		prefix = "/etc/php" + strings.Replace(base, ".", "", 1) + "/"
		available = prefix + "conf.available/"
	default:
		return nil, fmt.Errorf("unsupported OS %q (want alpine or debian)", osID)
	}

	env := make(map[string]string)
	applyBuildEnv("/container/build", env)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	phpConfigPath, _ := exec.LookPath("php-config")
	phpizePath, _ := exec.LookPath("phpize")
	peclPath, _ := exec.LookPath("pecl")
	verbose := env["DEBUG_MODE"] == "true" ||
		strings.EqualFold(env["SHOW_OUTPUT"], "true") ||
		strings.EqualFold(env["CONTAINER_LOG_LEVEL"], "debug") ||
		strings.EqualFold(env["CONTAINER_LOG_LEVEL"], "trace")

	return &extConfig{
		OS:                osID,
		PHPVersion:        version,
		PHPBase:           base,
		PHPMajor:          major,
		Prefix:            prefix,
		ModulesAvailable:  available,
		ExtensionsRoot:    "",
		RegistryPath:      "/container/data/php/modules.yaml",
		PHPSourceDir:      "/tmp/php-src",
		PHPTarball:        "/tmp/php.tar.gz",
		PHPConfigPath:     phpConfigPath,
		PHPizePath:        phpizePath,
		PeclPath:          peclPath,
		BuildSessionNonce: buildSessionNonce(),
		RestartFPM:        true,
		Verbose:           verbose,
		Env:               env,
		Runner:            runner,
		Out:               os.Stdout,
		Err:               os.Stderr,
	}, nil
}

func buildEnvOrder(root, imageName string) []string {
	var out []string
	seen := map[string]bool{}
	if raw, err := os.ReadFile(filepath.Join(root, "build.log")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			parts := strings.Split(line, "|")
			if len(parts) < 2 {
				continue
			}
			if f := strings.Fields(strings.TrimSpace(parts[1])); len(f) >= 3 && f[0] == "IMAGE:" {
				flat := strings.ReplaceAll(f[1], "/", "_")
				if !seen[flat] {
					seen[flat] = true
					out = append(out, flat)
				}
			}
		}
	}
	if imageName != "" {
		flat := strings.ReplaceAll(imageName, "/", "_")
		if !seen[flat] {
			out = append(out, flat)
		}
	}
	return out
}

func unquoteBuildVal(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		inner := v[1 : len(v)-1]
		return strings.ReplaceAll(inner, "'\\''", "'")
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func applyBuildEnvFiles(dir string, files []string, env map[string]string) {
	for _, fn := range files {
		raw, err := os.ReadFile(filepath.Join(dir, fn))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			i := strings.IndexByte(line, '=')
			if i < 0 {
				continue
			}
			name := strings.TrimSpace(line[:i])
			if name == "" || strings.Contains(name, "/") {
				continue
			}
			env[name] = unquoteBuildVal(line[i+1:])
		}
	}
}

func applyBuildEnv(root string, env map[string]string) {
	imageName := env["IMAGE_NAME"]
	if imageName == "" {
		imageName = os.Getenv("IMAGE_NAME")
	}
	for _, flat := range buildEnvOrder(root, imageName) {
		dir := filepath.Join(root, flat, "env")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var files, subdirs []string
		for _, e := range entries {
			if e.IsDir() {
				subdirs = append(subdirs, e.Name())
			} else {
				files = append(files, e.Name())
			}
		}
		sort.Strings(files)
		sort.Strings(subdirs)
		applyBuildEnvFiles(dir, files, env)
		for _, sd := range subdirs {
			sub := filepath.Join(dir, sd)
			ents, err := os.ReadDir(sub)
			if err != nil {
				continue
			}
			var sfiles []string
			for _, e := range ents {
				if !e.IsDir() {
					sfiles = append(sfiles, e.Name())
				}
			}
			sort.Strings(sfiles)
			applyBuildEnvFiles(sub, sfiles, env)
		}
	}
}

func buildSessionNonce() string {
	if data, err := os.ReadFile("/proc/sys/kernel/random/uuid"); err == nil {
		uuid := strings.TrimSpace(string(data))
		if len(uuid) >= 8 {
			return uuid[:8]
		}
	}
	return strconv.Itoa(os.Getpid())
}

func parsePHPVersion(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "PHP ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				return fields[1]
			}
		}
	}
	return ""
}

func (c *extConfig) extensionDir() string {
	if c.extensionDirLoaded {
		return c.ExtensionDir
	}
	c.extensionDirLoaded = true
	if c.ExtensionDir != "" {
		return c.ExtensionDir
	}
	if out, err := c.Runner.Output("", "php-config", "--extension-dir"); err == nil {
		if dir := strings.TrimSpace(string(out)); dir != "" {
			c.ExtensionDir = dir
			return dir
		}
	}
	if out, err := c.Runner.Output("", "php", "-r", "echo ini_get(\"extension_dir\");"); err == nil {
		c.ExtensionDir = strings.TrimSpace(string(out))
	}
	return c.ExtensionDir
}

func (c *extConfig) extensionExists(module string) bool {
	dir := c.extensionDir()
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, module+".so"))
	return err == nil
}

func (c *extConfig) phpModules() []string {
	out, err := c.Runner.Output("", "php", "-m")
	if err != nil {
		return nil
	}
	var modules []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			modules = append(modules, line)
		}
	}
	return modules
}

func (c *extConfig) isBuiltinLoaded(module string) bool {
	want := strings.ToLower(module)
	for _, have := range c.phpModules() {
		lower := strings.ToLower(have)
		if lower == want || (strings.HasPrefix(lower, "zend") && strings.HasSuffix(lower, want)) {
			return true
		}
	}
	return false
}

func (c *extConfig) enabledModules() []string {
	keys := make([]string, 0)
	for k := range c.Env {
		if strings.HasPrefix(k, "PHP_MODULE_ENABLE_") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	opensslBuilt := c.iniExists("openssl")
	var modules []string
	for _, k := range keys {
		if !strings.Contains(strings.ToLower(c.Env[k]), "true") {
			continue
		}
		name := strings.ToLower(strings.TrimPrefix(k, "PHP_MODULE_ENABLE_"))
		if name == "openssl" && !opensslBuilt {
			continue
		}
		modules = append(modules, name)
	}
	return modules
}

func (c *extConfig) iniPath(module string) string {
	return filepath.Join(c.ModulesAvailable, module+".ini")
}

func (c *extConfig) iniExists(module string) bool {
	_, err := os.Stat(c.iniPath(module))
	return err == nil
}

func (c *extConfig) availableModules() []string {
	entries, err := os.ReadDir(c.ModulesAvailable)
	if err != nil {
		return nil
	}
	var modules []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".ini") {
			modules = append(modules, strings.TrimSuffix(e.Name(), ".ini"))
		}
	}
	sort.Strings(modules)
	return modules
}

func parsePriority(iniPath string) string {
	data, err := os.ReadFile(iniPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		idx := strings.Index(strings.ToLower(line), ";priority")
		if idx < 0 {
			continue
		}
		rest := line[idx+len(";priority"):]
		rest = strings.TrimSpace(strings.TrimPrefix(rest, " "))
		if strings.HasPrefix(rest, "=") {
			value := strings.TrimSpace(rest[1:])
			if i := strings.IndexByte(value, '='); i >= 0 {
				value = strings.TrimSpace(value[:i])
			}
			return value
		}
		return ""
	}
	return ""
}

func (c *extConfig) linkName(module string) string {
	return parsePriority(c.iniPath(module)) + "-" + module + ".ini"
}

func (c *extConfig) linkPath(module string) string {
	return filepath.Join(c.Prefix, "conf.d", c.linkName(module))
}

func (c *extConfig) builtinToggle(module, state string) error {
	if module != "opcache" {
		fmt.Fprintf(c.Err, "[php-ext] ERROR '%s' is built into PHP and has no runtime toggle\n", module)
		return fmt.Errorf("module %q is built into PHP and has no runtime toggle", module)
	}
	value := "1"
	if state == "disable" {
		value = "0"
	}
	override := filepath.Join(c.Prefix, "conf.d", "99-php-ext-override.ini")
	if err := os.MkdirAll(filepath.Dir(override), 0755); err != nil {
		return err
	}
	var kept []string
	if data, err := os.ReadFile(override); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "opcache.enable=") {
				continue
			}
			kept = append(kept, line)
		}
		for len(kept) > 0 && kept[len(kept)-1] == "" {
			kept = kept[:len(kept)-1]
		}
	}
	kept = append(kept, "opcache.enable="+value)
	if err := os.WriteFile(override, []byte(strings.Join(kept, "\n")+"\n"), 0644); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "[php-ext] %sd builtin module %s (opcache.enable=%s)\n", state, module, value)
	return nil
}

func (c *extConfig) enableAvailable(module string) error {
	dest := c.linkPath(module)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	_ = os.Remove(dest)
	return os.Symlink(c.iniPath(module), dest)
}

func (c *extConfig) disableAvailable(module string) error {
	err := os.Remove(c.linkPath(module))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (c *extConfig) enableNamed(module string) error {
	if !c.iniExists(module) {
		fmt.Fprintf(c.Err, "[php-ext] ERROR Requested enabling '%s' module however it doesn't exist!\n", module)
		return fmt.Errorf("module %q does not exist", module)
	}
	if !c.extensionExists(module) {
		return c.builtinToggle(module, "enable")
	}
	fmt.Fprintf(c.Out, "Enabling %s\n", module)
	return c.enableAvailable(module)
}

func (c *extConfig) disableNamed(module string) error {
	if !c.iniExists(module) {
		fmt.Fprintf(c.Out, "[php-ext] WARN Requested disabling '%s' module however it doesn't exist!\n", module)
		return nil
	}
	if !c.extensionExists(module) {
		return c.builtinToggle(module, "disable")
	}
	fmt.Fprintf(c.Out, "Disabling %s\n", module)
	return c.disableAvailable(module)
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *extConfig) debugf(format string, a ...any) {
	if c != nil && c.Verbose {
		fmt.Fprintf(c.Out, format, a...)
	}
}

func (c *extConfig) debugln(a ...any) {
	if c != nil && c.Verbose {
		fmt.Fprintln(c.Out, a...)
	}
}

func (c *extConfig) enableModule(arg string) error {
	switch strings.ToLower(arg) {
	case "all":
		c.debugln("[php-ext] Enabling All Modules")
		var first error
		for _, module := range c.availableModules() {
			c.debugf("[php-ext] Enabling %s\n", c.iniPath(module))
			first = firstErr(first, c.enableAvailable(module))
		}
		return first
	case "core":
		var first error
		for _, module := range c.enabledModules() {
			if strings.HasPrefix(module, "json") {
				continue
			}
			if c.iniExists(module) {
				if !c.extensionExists(module) && c.isBuiltinLoaded(module) {
					if strings.EqualFold(module, "opcache") {
						first = firstErr(first, c.builtinToggle(module, "enable"))
					}
					continue
				}
				c.debugf("[php-ext] Enabling '%s' module\n", module)
				first = firstErr(first, c.enableAvailable(module))
				continue
			}
			if !c.isBuiltinLoaded(module) {
				fmt.Fprintf(c.Err, "[php-ext] ERROR Requested enabling '%s' module however it doesn't exist!\n", module)
				first = firstErr(first, fmt.Errorf("module %q does not exist", module))
				continue
			}
			fmt.Fprintf(c.Out, "[php-ext] WARN '%s' module is built into PHP, creating placeholder config\n", module)
			if err := os.WriteFile(c.iniPath(module), []byte(";priority=10\n"), 0644); err != nil {
				first = firstErr(first, err)
				continue
			}
			first = firstErr(first, c.enableAvailable(module))
		}
		if c.PHPMajor != "8" && c.iniExists("json") {
			first = firstErr(first, c.enableAvailable("json"))
		}
		return first
	case "optional":
		c.debugln("** Activating Optional Modules")
		enabled := map[string]bool{}
		for _, m := range c.enabledModules() {
			enabled[m] = true
		}
		var first error
		for _, module := range c.availableModules() {
			if enabled[module] {
				continue
			}
			c.debugf("[php-ext] Enabling %s\n", module)
			first = firstErr(first, c.enableAvailable(module))
		}
		return first
	case "":
		fmt.Fprintln(c.Out, "** Enable Module")
		fmt.Fprintln(c.Out, "Commands: all | core | optional | (modulename)")
		return nil
	default:
		return c.enableNamed(arg)
	}
}

func (c *extConfig) disableModule(arg string) error {
	switch strings.ToLower(arg) {
	case "all":
		fmt.Fprintln(c.Out, "**Disabling All Modules")
		var first error
		for _, module := range c.availableModules() {
			first = firstErr(first, c.disableAvailable(module))
		}
		return first
	case "core":
		var first error
		for _, module := range c.enabledModules() {
			if !c.iniExists(module) {
				fmt.Fprintf(c.Out, "[php-ext] WARN Requested disabling %s however it doesn't exist!\n", module)
				continue
			}
			if !c.extensionExists(module) && c.isBuiltinLoaded(module) && strings.EqualFold(module, "opcache") {
				first = firstErr(first, c.builtinToggle(module, "disable"))
				continue
			}
			fmt.Fprintf(c.Out, "Disabling %s\n", module)
			first = firstErr(first, c.disableAvailable(module))
		}
		return first
	case "optional":
		fmt.Fprintln(c.Out, "** Disabling Optional Modules")
		enabled := map[string]bool{}
		for _, m := range c.enabledModules() {
			enabled[m] = true
		}
		var first error
		for _, module := range c.availableModules() {
			if enabled[module] {
				continue
			}
			fmt.Fprintf(c.Out, "Disabling %s\n", module)
			first = firstErr(first, c.disableAvailable(module))
		}
		return first
	case "reset":
		dir := filepath.Join(c.Prefix, "conf.d")
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		var first error
		for _, e := range entries {
			first = firstErr(first, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
		return first
	case "":
		fmt.Fprintln(c.Out, "** Disable Module")
		fmt.Fprintln(c.Out, "Commands: all | core | optional | (modulename)")
		return nil
	default:
		return c.disableNamed(arg)
	}
}

func (c *extConfig) listModules(arg string) error {
	switch strings.ToLower(arg) {
	case "all":
		fmt.Fprintln(c.Out, "[php-ext] Listing All Modules")
		for _, module := range c.availableModules() {
			fmt.Fprintln(c.Out, module)
		}
		return nil
	case "core":
		fmt.Fprintln(c.Out, "[php-ext] Listing Core Modules")
		for _, module := range c.enabledModules() {
			if c.iniExists(module) {
				fmt.Fprintln(c.Out, module)
			} else {
				fmt.Fprintf(c.Out, "** ERROR: '%s' module enabled but doesn't exist\n", module)
			}
		}
		return nil
	case "optional":
		fmt.Fprintln(c.Out, "[php-ext] Listing Optional Modules")
		enabled := map[string]bool{}
		for _, m := range c.enabledModules() {
			enabled[m] = true
		}
		for _, module := range c.availableModules() {
			if !enabled[module] {
				fmt.Fprintln(c.Out, module)
			}
		}
		return nil
	case "":
		fmt.Fprintln(c.Out, "** List Modules")
		fmt.Fprintln(c.Out, "Commands: all | core | optional")
		return nil
	default:
		return fmt.Errorf("unknown list argument %q (want all|core|optional)", arg)
	}
}

func (c *extConfig) info(arg string) error {
	switch strings.ToLower(arg) {
	case "base":
		fmt.Fprintln(c.Out, c.PHPBase)
	case "base_alt":
		fmt.Fprintln(c.Out, strings.Replace(c.PHPBase, ".", "", 1))
	case "modules_path":
		fmt.Fprintln(c.Out, c.ModulesAvailable)
	case "prefix":
		fmt.Fprintln(c.Out, c.Prefix)
	case "version":
		fmt.Fprintln(c.Out, c.PHPVersion)
	case "help":
		fmt.Fprintln(c.Out, "Commands: base | modules_path | prefix | version")
	case "":
		fmt.Fprintln(c.Out, "** Info")
		fmt.Fprintln(c.Out, "Commands: base | modules_path | prefix | version")
	default:
		return fmt.Errorf("unknown info argument %q (want base|base_alt|modules_path|prefix|version)", arg)
	}
	return nil
}

func hasPriorityWord(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, field := range strings.FieldsFunc(string(data), func(r rune) bool {
		return !(r == '_' || r == '-' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9'))
	}) {
		if strings.EqualFold(field, "priority") {
			return true
		}
	}
	return false
}

func (c *extConfig) prepare() error {
	if err := os.MkdirAll(c.ModulesAvailable, 0755); err != nil {
		return err
	}
	confDir := filepath.Join(c.Prefix, "conf.d")
	entries, err := os.ReadDir(confDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ini") {
			continue
		}
		path := filepath.Join(confDir, e.Name())
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		files = append(files, path)
	}
	sort.Strings(files)
	for _, path := range files {
		name := filepath.Base(path)
		stem := strings.TrimSuffix(name, ".ini")
		if len(stem) < 2 || stem[0] < '0' || stem[0] > '9' || stem[1] < '0' || stem[1] > '9' {
			newPath := filepath.Join(confDir, "20_"+name)
			if err := os.Rename(path, newPath); err != nil {
				return err
			}
			path = newPath
			name = filepath.Base(path)
			stem = strings.TrimSuffix(name, ".ini")
		}
		if hasPriorityWord(path) {
			continue
		}
		priority := stem
		if i := strings.IndexByte(stem, '_'); i >= 0 {
			priority = stem[:i]
		}
		fh, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(fh, ";priority=%s\n", priority); err != nil {
			fh.Close()
			return err
		}
		if err := fh.Close(); err != nil {
			return err
		}
		if len(name) < 4 {
			continue
		}
		dest := filepath.Join(c.ModulesAvailable, name[3:])
		if err := os.Rename(path, dest); err != nil {
			return err
		}
	}
	return nil
}

func (c *extConfig) restartPHPFPM() {
	if !c.RestartFPM {
		return
	}
	out, err := c.Runner.Output("", "pgrep", "-f", "php-fpm: master process")
	if err != nil {
		return
	}
	count := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	if count >= 1 {
		_ = c.Runner.Run("", "pkill", "php-fpm")
	}
}

func (c *extConfig) runPackage(verb string, args ...string) error {
	argv := append([]string{"package", verb}, args...)
	return c.Runner.Run("", "nfx", argv...)
}

func (c *extConfig) buildSessionVirtual() string {
	image := c.Env["IMAGE_NAME"]
	if image == "" {
		image = "php-fpm"
	}
	image = strings.Map(func(r rune) rune {
		if ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9') ||
			r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, image)
	return ".php-modules-" + image + "-build-" + c.BuildSessionNonce
}

func (c *extConfig) prepareSource(version, sha string) error {
	if version == "" {
		version = c.PHPVersion
	}
	if st, err := os.Stat(filepath.Join(c.PHPSourceDir, "ext")); err == nil && st.IsDir() {
		return nil
	}
	fmt.Fprintf(c.Out, "php-ext: fetching PHP %s source for bundled extensions\n", version)
	if err := os.MkdirAll(c.PHPSourceDir, 0755); err != nil {
		return err
	}
	url := "https://www.php.net/distributions/php-" + version + ".tar.gz"
	if err := c.Runner.Run("", "curl", "-fsSL", url, "-o", c.PHPTarball); err != nil {
		return err
	}
	if sha != "" {
		fh, err := os.Open(c.PHPTarball)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, fh)
		closeErr := fh.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, sha) {
			return fmt.Errorf("php-ext: sha256 mismatch for %s: got %s want %s", c.PHPTarball, got, sha)
		}
	}
	return c.Runner.Run("", "tar", "xzf", c.PHPTarball, "--strip-components=1", "-C", c.PHPSourceDir)
}

func (c *extConfig) buildBundledModule(module string, registry *php.Registry) error {
	modulePlan, err := registry.ResolveForDistro(module, c.PHPVersion, c.OS)
	if err != nil {
		return err
	}
	configure := strings.Join(modulePlan.Configure, " ")
	configure = strings.Replace(configure, "=shared,", "=", 1)
	configure = strings.ReplaceAll(configure, "=shared", "")
	configure = strings.TrimSpace(configure)
	if configure == "" {
		return fmt.Errorf("php-ext: no configure flags registered for bundled module '%s'", module)
	}
	if err := c.prepareSource(modulePlan.PHPVersion, modulePlan.PHPSHA256); err != nil {
		return err
	}
	extDir := filepath.Join(c.PHPSourceDir, "ext", module)
	if _, err := os.Stat(filepath.Join(extDir, "config.m4")); err != nil {
		if _, altErr := os.Stat(filepath.Join(extDir, "config0.m4")); altErr == nil {
			if copyErr := copyFile(filepath.Join(extDir, "config0.m4"), filepath.Join(extDir, "config.m4")); copyErr != nil {
				return copyErr
			}
		} else {
			version := modulePlan.PHPVersion
			if version == "" {
				version = c.PHPVersion
			}
			return fmt.Errorf("php-ext: bundled extension '%s' not present in PHP %s", module, version)
		}
	}
	fmt.Fprintf(c.Out, "php-ext: building bundled extension %s\n", module)
	nproc := ""
	if out, err := c.Runner.Output("", "nproc"); err == nil {
		nproc = strings.TrimSpace(string(out))
	}
	jobs := "-j" + nproc
	phpConfig := c.PHPConfigPath
	if phpConfig == "" {
		phpConfig = "php-config"
	}
	flags := append([]string{"--with-php-config=" + phpConfig}, strings.Fields(configure)...)
	if st, err := os.Stat(filepath.Join(c.PHPSourceDir, "ext", "lexbor", "lexbor")); err == nil && st.IsDir() {
		flags = append(flags, "CPPFLAGS=-I"+c.PHPSourceDir+" -I"+filepath.Join(c.PHPSourceDir, "ext", "lexbor"))
	}

	if err := c.Runner.RunDiscardStdout(extDir, "phpize"); err != nil {
		return err
	}
	if err := c.Runner.RunDiscardStdout(extDir, "./configure", flags...); err != nil {
		return err
	}
	if err := c.Runner.RunDiscardStdout(extDir, "make", jobs); err != nil {
		return err
	}
	return c.Runner.RunDiscardStdout(extDir, "make", "install")
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}

func (c *extConfig) installPECL(spec string) error {
	pkg := spec
	if _, rest, ok := strings.Cut(spec, "="); ok {
		pkg = rest
	}
	if err := c.Runner.Run("", "pecl", "install", pkg); err == nil {
		return nil
	}
	if strings.Contains(pkg, "://") {
		return fmt.Errorf("pecl install %s failed", pkg)
	}
	return c.Runner.Run("", "pecl", "install", "https://pecl.php.net/get/"+pkg+".tgz")
}

func (c *extConfig) cleanupBuildSession(virtual string, buildDeps []string) {
	root := c.ExtensionsRoot
	if root == "" {
		if dir := c.extensionDir(); dir != "" {
			root = filepath.Dir(dir)
		}
	}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, ".so") {
			_ = c.Runner.Run("", "strip", "--strip-all", path)
		}
		return nil
	})
	_ = os.RemoveAll(c.PHPSourceDir)
	_ = os.RemoveAll(c.PHPTarball)
	_ = os.RemoveAll("/tmp/pear")
	_ = os.Remove("/root/.pearrc")
	if c.OS == "alpine" {
		_ = c.runPackage("remove", virtual)
	} else if len(buildDeps) > 0 {
		_ = c.runPackage("remove", buildDeps...)
	}
}

func (c *extConfig) loadedPHPModules() map[string]bool {
	loaded := map[string]bool{}
	out, err := c.Runner.Output("", "php", "-m")
	if err != nil {
		return loaded
	}
	for _, line := range strings.Split(string(out), "\n") {
		if n := strings.ToLower(strings.TrimSpace(line)); n != "" {
			loaded[n] = true
			if strings.HasPrefix(n, "zend ") {
				loaded[strings.TrimSpace(strings.TrimPrefix(n, "zend "))] = true
			}
		}
	}
	return loaded
}

func (c *extConfig) installModules(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(c.Err, "php-ext: install needs at least one module")
		return fmt.Errorf("install needs at least one module")
	}
	registry, err := php.Load(c.RegistryPath)
	if err != nil {
		return err
	}
	request := strings.Join(args, " ")
	if len(args) == 1 && strings.EqualFold(args[0], "core") {
		loaded := c.loadedPHPModules()
		var want []string
		for _, module := range c.enabledModules() {
			if loaded[strings.ToLower(module)] {
				continue
			}
			want = append(want, module)
		}
		if len(want) == 0 {
			fmt.Fprintf(c.Out, "php-ext: all enabled modules are already provided by PHP\n")
			return nil
		}
		request = strings.Join(want, " ")
	}
	plan, err := registry.ResolveForDistro(request, c.PHPVersion, c.OS)
	if err != nil {
		return err
	}

	if err := c.runPackage("update"); err != nil {
		return err
	}

	var buildDeps []string
	switch c.OS {
	case "debian":
		buildDeps = []string{"build-essential", "autoconf", "bison", "re2c", "pkg-config",
			"dpkg-dev", "file", "linux-libc-dev", "curl",
			"patch", "perl", "ca-certificates", "xz-utils", "libargon2-dev", "libpcre2-dev"}
		if c.PHPizePath == "" || c.PHPConfigPath == "" || c.PeclPath == "" {
			buildDeps = append(buildDeps, "php-dev")
		}
	default: // alpine
		buildDeps = []string{"build-base", "autoconf", "bison", "re2c", "pkgconf",
			"dpkg-dev", "dpkg", "file", "g++", "gcc", "libc-dev", "linux-headers", "make", "curl",
			"coreutils", "grep", "sed", "patch", "perl", "argon2-dev", "pcre2-dev"}
	}
	buildDeps = append(buildDeps, plan.BuildDeps...)
	virtual := c.buildSessionVirtual()
	sessionInstalled := len(plan.Bundled)+len(plan.PECL) > 0
	if sessionInstalled {
		var err error
		if c.OS == "alpine" {
			err = c.runPackage("install", append([]string{"--virtual", virtual}, buildDeps...)...)
		} else {
			err = c.runPackage("install", buildDeps...)
		}
		if err != nil {
			return err
		}
	}

	loadedPHP := c.loadedPHPModules()
	builtBundled := 0
	for _, module := range plan.Bundled {
		if loadedPHP[strings.ToLower(module)] {
			fmt.Fprintf(c.Out, "php-ext: %s already provided by PHP, skipping build\n", module)
			continue
		}
		if err := c.buildBundledModule(module, registry); err != nil {
			return err
		}
		builtBundled++
	}

	builtPECL := 0
	if len(plan.PECL) > 0 {
		if err := c.Runner.Run("", "pecl", "update-channels"); err != nil {
			return err
		}
		for _, spec := range plan.PECL {
			if err := c.installPECL(spec); err != nil {
				return err
			}
			builtPECL++
		}
	}

	if err := os.MkdirAll(c.ModulesAvailable, 0755); err != nil {
		return err
	}
	for _, entry := range plan.INI {
		module, rest, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		iniType, priorityStr, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		priority, err := strconv.Atoi(priorityStr)
		if err != nil {
			priority = 20
		}
		content := fmt.Sprintf(";priority=%d\n%s=%s.so\n", priority, iniType, module)
		if err := os.WriteFile(c.iniPath(module), []byte(content), 0644); err != nil {
			return err
		}
		_ = c.enableNamed(module)
	}

	if sessionInstalled {
		c.cleanupBuildSession(virtual, buildDeps)
	}
	if len(plan.RunDeps) > 0 {
		_ = c.runPackage("install", plan.RunDeps...)
	}
	_ = c.runPackage("cleanup")
	fmt.Fprintf(c.Out, "php-ext: built %d bundled and %d PECL module(s) for PHP %s\n", builtBundled, builtPECL, c.PHPVersion)
	return nil
}

func runExt(args []string) int {
	return runExtMode(args, false)
}

func runExtSymlink(args []string) int {
	return runExtMode(args, true)
}

func runExtMode(args []string, viaSymlink bool) int {
	if len(args) == 0 {
		if viaSymlink {
			extUsage(os.Stdout)
			return 0
		}
		extUsage(os.Stderr)
		return 2
	}
	switch strings.ToLower(args[0]) {
	case "help", "-h", "--help":
		extHelp(os.Stdout)
		return 0
	}

	cfg, err := loadExtConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "php-ext: %v\n", err)
		return 1
	}
	arg := ""
	if len(args) > 1 {
		arg = strings.Join(args[1:], " ")
		if args[0] != "install" {
			arg = args[1]
		}
	}

	var opErr error
	switch strings.ToLower(args[0]) {
	case "enable":
		opErr = cfg.enableModule(arg)
		cfg.restartPHPFPM()
	case "disable":
		opErr = cfg.disableModule(arg)
		cfg.restartPHPFPM()
	case "install":
		opErr = cfg.installModules(args[1:])
	case "info":
		opErr = cfg.info(arg)
	case "list":
		opErr = cfg.listModules(arg)
	case "prepare":
		opErr = cfg.prepare()
	default:
		fmt.Fprintf(os.Stderr, "php-ext: unknown command %q\n\n", args[0])
		extUsage(os.Stderr)
		return 2
	}
	if opErr != nil {
		if strings.ToLower(args[0]) == "install" && len(args) == 1 {
			return 2
		}
		fmt.Fprintf(os.Stderr, "php-ext: %v\n", opErr)
		return 1
	}
	return 0
}

func extUsage(out io.Writer) {
	fmt.Fprintln(out, "PHP Module Tool")
	fmt.Fprintln(out, "Commands: enable | disable | install | list | info | help")
}

func extHelp(out io.Writer) {
	fmt.Fprint(out, `
PHP Module Tool - Use this to
Syntax: php-ext <command> <argument>

Command: enable | disable | install | list | help
   enable - Enable a module for usage
   disable - Disable a mdule for usage
   install - Build and enable one or more registry modules
   info - Get information about the PHP install
   list - List available modules
   prepare - Collect conf.d inis into conf.available
   help - This is it

Argument: all | core | optional | <module_name>
   all - Every Module
   core - Modules set via environment variable PHP_MODULE_ENABLE_*=TRUE
   optional - All other modules not explicitly set with PHP_MODULE_ENABLE_*=TRUE
   module_name - The PHP Extension name ie 'zip'
`)
}
