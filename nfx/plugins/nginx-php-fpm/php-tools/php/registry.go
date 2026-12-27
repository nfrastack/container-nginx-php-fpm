// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

// reads the shared extension registry and resolves build/run deps before an image or ownstream build starts

package php

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Registry struct {
	Version     int                   `yaml:"version"`
	PHPVersions map[string]PHPRelease `yaml:"php_versions"`
	Core        []string              `yaml:"core_modules"`
	Full        []string              `yaml:"full_modules"`
	Modules     map[string]*Module    `yaml:"modules"`
}

type PHPRelease struct {
	Version string `yaml:"version"`
	SHA256  string `yaml:"sha256"`
}

type Module struct {
	Kind            string            `yaml:"kind"`
	KindVersions    map[string]string `yaml:"kind_versions"`
	PECL            string            `yaml:"pecl"`
	Version         string            `yaml:"version"`
	Versions        map[string]string `yaml:"versions"`
	Configure       string            `yaml:"configure"`
	Configures      map[string]string `yaml:"configures"`
	Requires        []string          `yaml:"requires"`
	BuildDepsAlpine []string          `yaml:"build_deps_alpine"`
	BuildDepsDebian []string          `yaml:"build_deps_debian"`
	RunDepsAlpine   []string          `yaml:"run_deps_alpine"`
	RunDepsDebian   []string          `yaml:"run_deps_debian"`
	INI             string            `yaml:"ini"`
	Priority        int               `yaml:"priority"`
	PHP             string            `yaml:"php"`
	Buildable       bool              `yaml:"buildable"`
}

type Plan struct {
	Modules    []string `json:"modules"`
	Bundled    []string `json:"bundled"`
	PECL       []string `json:"pecl"`
	Configure  []string `json:"configure"`
	BuildDeps  []string `json:"build_deps"`
	RunDeps    []string `json:"run_deps"`
	INI        []string `json:"ini"`
	PHPVersion string   `json:"php_version,omitempty"`
	PHPSHA256  string   `json:"php_sha256,omitempty"`
}

func Load(path string) (*Registry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Registry
	if err := yaml.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	if r.Version != 1 {
		return nil, fmt.Errorf("unsupported registry version %d", r.Version)
	}
	for name, m := range r.Modules {
		if m == nil {
			return nil, fmt.Errorf("module %q is empty", name)
		}
		if m.Kind == "" {
			if m.Configure != "" || len(m.Configures) > 0 {
				m.Kind = "bundled"
			} else {
				m.Kind = "pecl"
			}
		}
		if m.Kind != "bundled" && m.Kind != "pecl" {
			return nil, fmt.Errorf("module %q has invalid kind %q", name, m.Kind)
		}
		if m.Kind == "pecl" && m.PECL == "" {
			m.PECL = name
		}
		if m.INI == "" {
			m.INI = "extension"
		}
		if m.INI == "none" {
			m.Priority = 0
		}
		if m.Priority == 0 {
			m.Priority = 20
		}
	}
	return &r, nil
}

func (r *Registry) List(phpVersion string) ([]string, error) {
	var names []string
	for name, m := range r.Modules {
		ok, err := PHPCompatible(m.PHP, phpVersion)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if ok && m.Buildable {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// depsFor returns the build/run dependency names for a distro, falling
// back to the (Alpine) default lists when a distro-specific list is absent.
func (m *Module) buildDepsFor(distro string) []string {
	if distro == "debian" && len(m.BuildDepsDebian) > 0 {
		return m.BuildDepsDebian
	}
	return m.BuildDepsAlpine
}

func (m *Module) runDepsFor(distro string) []string {
	if distro == "debian" && len(m.RunDepsDebian) > 0 {
		return m.RunDepsDebian
	}
	return m.RunDepsAlpine
}

func (r *Registry) Resolve(request, phpVersion string) (*Plan, error) {
	return r.ResolveForDistro(request, phpVersion, "alpine")
}

func (r *Registry) ResolveForDistro(request, phpVersion, distro string) (*Plan, error) {
	request = strings.TrimSpace(request)
	var requested []string
	isAlias := false
	switch request {
	case "all":
		var err error
		requested, err = r.List(phpVersion)
		if err != nil {
			return nil, err
		}
		isAlias = true
	case "core":
		requested = append([]string(nil), r.Core...)
		isAlias = true
	case "full":
		requested = append([]string(nil), r.Full...)
		isAlias = true
		if len(requested) == 0 {
			var err error
			requested, err = r.List(phpVersion)
			if err != nil {
				return nil, err
			}
		}
	default:
		requested = strings.Fields(request)
	}
	if isAlias {
		var filtered []string
		for _, name := range requested {
			m, ok := r.Modules[name]
			if !ok {
				continue
			}
			okCompat, err := PHPCompatible(m.PHP, phpVersion)
			if err != nil || !okCompat || !m.Buildable {
				continue
			}
			filtered = append(filtered, name)
		}
		requested = filtered
	}
	p := &Plan{}
	if release, ok := r.PHPVersions[phpBranch(phpVersion)]; ok {
		p.PHPVersion = release.Version
		p.PHPSHA256 = release.SHA256
	}
	seen := map[string]bool{}
	visiting := map[string]bool{}
	buildDeps := map[string]bool{}
	runDeps := map[string]bool{}
	var visit func(string) error
	visit = func(raw string) error {
		name, pin, hasPin := strings.Cut(raw, "+")
		if seen[name] {
			return nil
		}
		if visiting[name] {
			return fmt.Errorf("dependency cycle at %q", name)
		}
		m, ok := r.Modules[name]
		if !ok {
			return fmt.Errorf("unknown module %q", name)
		}
		if !m.Buildable {
			return fmt.Errorf("module %q is not buildable on this platform", name)
		}
		compatible, err := PHPCompatible(m.PHP, phpVersion)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if !compatible {
			return fmt.Errorf("module %q requires PHP %s (have %s)", name, m.PHP, phpVersion)
		}
		visiting[name] = true
		for _, dep := range m.Requires {
			if err := visit(dep); err != nil {
				return err
			}
		}
		delete(visiting, name)
		seen[name] = true
		p.Modules = append(p.Modules, name)
		version := m.Version
		if hasPin {
			version = pin
		} else if len(m.Versions) > 0 {
			matched := ""
			for constraint, candidate := range m.Versions {
				ok, err := PHPCompatible(constraint, phpVersion)
				if err != nil {
					return fmt.Errorf("%s version constraint %q: %w", name, constraint, err)
				}
				if ok {
					if matched != "" {
						return fmt.Errorf("%s has overlapping PHP version constraints", name)
					}
					matched = candidate
				}
			}
			if matched != "" {
				version = matched
			}
		}
		kind := m.Kind
		if len(m.KindVersions) > 0 {
			matched := ""
			for constraint, candidate := range m.KindVersions {
				ok, err := PHPCompatible(constraint, phpVersion)
				if err != nil {
					return fmt.Errorf("%s kind constraint %q: %w", name, constraint, err)
				}
				if ok {
					if matched != "" {
						return fmt.Errorf("%s has overlapping PHP kind constraints", name)
					}
					matched = candidate
				}
			}
			if matched != "" {
				kind = matched
			}
		}
		if kind == "pecl" && version == "" {
			return fmt.Errorf("module %q has no PECL version", name)
		}
		configure := m.Configure
		if len(m.Configures) > 0 {
			matched := ""
			for constraint, candidate := range m.Configures {
				ok, err := PHPCompatible(constraint, phpVersion)
				if err != nil {
					return fmt.Errorf("%s configure constraint %q: %w", name, constraint, err)
				}
				if ok {
					if matched != "" {
						return fmt.Errorf("%s has overlapping configure constraints", name)
					}
					matched = candidate
				}
			}
			if matched != "" {
				configure = matched
			}
		}
		if kind == "pecl" {
			// A version entry containing "://" is a full tarball URL to
			// hand to `pecl install` verbatim (used for PHP versions newer
			// than the latest PECL release supports, e.g. PHP 8.6).
			spec := m.PECL + "-" + version
			if strings.Contains(version, "://") {
				spec = version
			}
			p.PECL = append(p.PECL, name+"="+spec)
		} else {
			p.Bundled = append(p.Bundled, name)
			if configure != "" {
				p.Configure = append(p.Configure, configure)
			}
		}
		if m.INI != "none" {
			p.INI = append(p.INI, fmt.Sprintf("%s=%s=%d", name, m.INI, m.Priority))
		}
		for _, d := range m.buildDepsFor(distro) {
			buildDeps[d] = true
		}
		for _, d := range m.runDepsFor(distro) {
			runDeps[d] = true
		}
		return nil
	}
	for _, name := range requested {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	p.BuildDeps = sortedKeys(buildDeps)
	p.RunDeps = sortedKeys(runDeps)
	return p, nil
}

func phpBranch(version string) string {
	parts := strings.Split(version, ".")
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return version
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func PHPCompatible(constraint, version string) (bool, error) {
	if strings.TrimSpace(constraint) == "" {
		return true, nil
	}
	have, err := versionNumbers(version)
	if err != nil {
		return false, fmt.Errorf("bad PHP version %q: %w", version, err)
	}
	for _, token := range strings.Fields(constraint) {
		op := ""
		for _, candidate := range []string{">=", "<=", ">", "<", "="} {
			if strings.HasPrefix(token, candidate) {
				op, token = candidate, strings.TrimPrefix(token, candidate)
				break
			}
		}
		if op == "" {
			op = "="
		}
		want, err := versionNumbers(token)
		if err != nil {
			return false, fmt.Errorf("bad PHP constraint %q: %w", token, err)
		}
		cmp := compareVersion(have, want)
		if op == "=" && strings.Count(token, ".") < 2 {
			cmp = 0
			for i := 0; i <= strings.Count(token, "."); i++ {
				if have[i] != want[i] {
					cmp = -1
					break
				}
			}
		}
		if op == ">=" && cmp < 0 || op == ">" && cmp <= 0 || op == "<=" && cmp > 0 || op == "<" && cmp >= 0 || op == "=" && cmp != 0 {
			return false, nil
		}
	}
	return true, nil
}

func versionNumbers(s string) ([3]int, error) {
	var out [3]int
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return out, fmt.Errorf("too many components")
	}
	for i, p := range parts {
		p = strings.TrimLeft(p, "v")
		for j, r := range p {
			if r < '0' || r > '9' {
				p = p[:j]
				break
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, err
		}
		out[i] = n
	}
	return out, nil
}

func compareVersion(a, b [3]int) int {
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func Shell(p *Plan) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	return fmt.Sprintf("PHP_RESOLVED_MODULES=%s\nPHP_BUNDLED_MODULES=%s\nPHP_BUNDLED_CONFIGURE=%s\nPHP_PECL_INSTALLS=%s\nPHP_EXTRA_BUILD_DEPS=%s\nPHP_EXTRA_RUN_DEPS=%s\nPHP_MODULE_INI=%s\nPHP_RESOLVED_PHP_VERSION=%s\nPHP_RESOLVED_PHP_SHA256=%s\n",
		quote(strings.Join(p.Modules, " ")), quote(strings.Join(p.Bundled, " ")),
		quote(strings.Join(p.Configure, " ")), quote(strings.Join(p.PECL, " ")),
		quote(strings.Join(p.BuildDeps, " ")), quote(strings.Join(p.RunDeps, " ")),
		quote(strings.Join(p.INI, " ")), quote(p.PHPVersion), quote(p.PHPSHA256))
}

func JSON(p *Plan) string {
	b, _ := json.MarshalIndent(p, "", "  ")
	return string(b)
}
