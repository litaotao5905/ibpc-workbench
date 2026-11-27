package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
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

func readMessage(r io.Reader) (request, error) {
	var req request
	var size uint32
	if err := binary.Read(r, binary.LittleEndian, &size); err != nil {
		return req, err
	}
	if size == 0 || size > maxMessage {
		return req, fmt.Errorf("invalid message size")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return req, err
	}
	return req, json.Unmarshal(data, &req)
}

func writeMessage(w io.Writer, reply response) error {
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	if len(data) > maxMessage {
		data = []byte(`{"ok":false,"code":"RESPONSE_TOO_LARGE","message":"目录条目过多"}`)
	}
	if err := binary.Write(w, binary.LittleEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	b := bridge{home: home, config: filepath.Join(home, ".config", "ibpc-local-bridge", "roots.json")}
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "chrome-extension://") {
		return b.cli(os.Args[1], os.Args[2:])
	}
	for {
		req, err := readMessage(os.Stdin)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := writeMessage(os.Stdout, b.handle(req)); err != nil {
			return err
		}
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
