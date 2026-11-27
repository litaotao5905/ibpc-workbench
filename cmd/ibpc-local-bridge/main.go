package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const hostName = "com.ibpc.workbench.bridge"
const version = "1.0.0"
const maxMessage = 1024 * 1024

type request struct {
	Op      string `json:"op"`
	Project string `json:"project_id"`
	Root    string `json:"root_id"`
	Path    string `json:"rel_path"`
	Offset  int64  `json:"offset"`
	Limit   int    `json:"limit"`
}

type response map[string]any

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	b := bridge{home: home, config: filepath.Join(home, ".config", "ibpc-local-bridge", "roots.json")}
	op := "serve"
	args := []string{}
	if len(os.Args) > 1 {
		op = os.Args[1]
		args = os.Args[2:]
	}
	switch op {
	case "serve":
		flags := flag.NewFlagSet("serve", flag.ContinueOnError)
		addr := flags.String("addr", defaultAddr, "listen address")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return errors.New("usage: ibpc-local-bridge serve [--addr host:port]")
		}
		return b.serve(*addr)
	case "install", "uninstall", "doctor":
		return b.cli(op, args)
	default:
		if strings.HasPrefix(op, "-") {
			return errors.New("usage: ibpc-local-bridge [serve|install|uninstall|doctor]")
		}
		return fmt.Errorf("unknown command %q", op)
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
