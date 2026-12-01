// This adapter is used only by bridge generation. FRB 1.80.1 reads the root
// package and its cbindgen configuration has parse_deps=false. No compilation
// command changes, and native builds must use Cargo directly.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(); err != nil {
		if status, ok := err.(*exec.ExitError); ok {
			os.Exit(status.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	realCargo := os.Getenv("NEXODESK_REAL_CARGO")
	if realCargo == "" {
		return fmt.Errorf("NEXODESK_REAL_CARGO must name the actual Cargo executable")
	}
	args := append([]string(nil), os.Args[1:]...)
	metadataMode := len(args) > 0 && args[0] == "metadata"
	if metadataMode {
		args = append(args, "--no-deps")
	}
	cmd := exec.Command(realCargo, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	var output bytes.Buffer
	if metadataMode {
		cmd.Stdout = &output
	}
	if err := cmd.Run(); err != nil || !metadataMode {
		return err
	}
	value, err := rootMetadata(output.Bytes(), args)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(value)
}

func rootMetadata(data []byte, args []string) (map[string]json.RawMessage, error) {
	var value map[string]json.RawMessage
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	var packages []struct {
		ID       string `json:"id"`
		Manifest string `json:"manifest_path"`
	}
	if err := json.Unmarshal(value["packages"], &packages); err != nil {
		return nil, err
	}
	manifest := ""
	for i, arg := range args {
		if arg == "--manifest-path" && i+1 < len(args) {
			manifest = args[i+1]
		}
		if strings.HasPrefix(arg, "--manifest-path=") {
			manifest = strings.TrimPrefix(arg, "--manifest-path=")
		}
	}
	if manifest == "" {
		var workspace string
		if err := json.Unmarshal(value["workspace_root"], &workspace); err != nil {
			return nil, err
		}
		manifest = filepath.Join(workspace, "Cargo.toml")
	}
	manifest, err := filepath.Abs(strings.TrimPrefix(manifest, `\\?\`))
	if err != nil {
		return nil, err
	}
	root := ""
	for _, pkg := range packages {
		if strings.EqualFold(filepath.Clean(pkg.Manifest), filepath.Clean(manifest)) {
			root = pkg.ID
			break
		}
	}
	if root == "" {
		return nil, fmt.Errorf("root manifest was not returned by Cargo metadata")
	}
	// cargo_metadata 0.14.2 requires resolve.root. This is the root identity
	// from Cargo's own package list, not a resolved external dependency graph.
	value["resolve"], err = json.Marshal(map[string]any{"root": root, "nodes": []any{}})
	return value, err
}
