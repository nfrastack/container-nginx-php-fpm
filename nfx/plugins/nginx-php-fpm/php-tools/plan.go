// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/nfrastack/container-nginx-php-fpm/nfx/plugins/nginx-php-fpm/php-tools/php"
)

func runPlan(args []string) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	registry := fs.String("registry", "", "YAML extension registry (required)")
	modules := fs.String("modules", "", "whitespace-separated modules, module+version pins, or all")
	phpVersion := fs.String("php-version", "", "target PHP version for compatibility checks")
	format := fs.String("format", "shell, json, or list", "shell, json, or list")
	distro := fs.String("distro", "alpine", "distro for dependency names (alpine|debian)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *registry == "" {
		fmt.Fprintln(os.Stderr, "php-tools plan: --registry is required")
		return 2
	}
	r, err := php.Load(*registry)
	if err != nil {
		fmt.Fprintf(os.Stderr, "php-tools plan: %v\n", err)
		return 1
	}
	if *format == "list" {
		names, err := r.List(*phpVersion)
		if err != nil {
			fmt.Fprintf(os.Stderr, "php-tools plan: %v\n", err)
			return 1
		}
		fmt.Println(strings.Join(names, " "))
		return 0
	}
	p, err := r.ResolveForDistro(*modules, *phpVersion, *distro)
	if err != nil {
		fmt.Fprintf(os.Stderr, "php-tools plan: %v\n", err)
		return 1
	}
	switch *format {
	case "shell":
		fmt.Print(php.Shell(p))
	case "json":
		fmt.Println(php.JSON(p))
	default:
		fmt.Fprintf(os.Stderr, "php-tools plan: unknown format %q\n", *format)
		return 2
	}
	return 0
}
