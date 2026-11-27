package main

import (
	"errors"
	"flag"
	"fmt"
	"ibpc-workbench/model"
	"os"
	"path/filepath"
	"strings"
)

const hostName = "com.ibpc.workbench.bridge"
const version = "2.0.0"

type request = model.LocalBridgeRequest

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
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return errors.New("usage: ibpc-local-bridge serve")
		}
		return b.serve()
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
