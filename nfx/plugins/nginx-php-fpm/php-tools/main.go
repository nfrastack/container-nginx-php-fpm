// SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
//
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"strings"
)

var (
	version   = "dev"
	buildTime = "unknown"
)

func main() {
	os.Exit(dispatch(os.Args[0], os.Args[1:]))
}

func basename(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

func dispatch(argv0 string, args []string) int {
	base := basename(argv0)
	var cmd string
	var rest []string
	aliases := map[string]string{
		"php-plan": "plan",
		"php-ext":  "ext",
	}
	if target, ok := aliases[base]; ok {
		cmd, rest = target, args
	} else if base != "php-tools" {
		usage()
		return 2
	} else {
		if len(args) == 0 {
			usage()
			return 2
		}
		cmd, rest = args[0], args[1:]
	}
	switch cmd {
	case "plan":
		return runPlan(rest)
	case "ext":
		if base == "php-ext" {
			return runExtSymlink(rest)
		}
		return runExt(rest)
	case "-h", "--help", "help":
		usage()
		return 0
	case "-V", "--version", "version":
		fmt.Printf("php-tools %s (%s)\n", version, buildTime)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "php-tools: unknown command %q\n\n", cmd)
		usage()
		return 2
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `php-tools - downstream php helpers (multicall)

Usage:
  php-tools <command> [args...]
  php-plan [args...]         via symlink php-plan -> php-tools
  php-ext [args...]          via symlink php-ext -> php-tools

Commands:
  plan        resolve PHP extension registry dependencies
  ext         PHP extension lifecycle (enable/disable/install/list/info)
`)
}
