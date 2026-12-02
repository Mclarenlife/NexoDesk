// nexodesk-release signs an already verified pair of desktop archives. The
// signing key is read from a private file, never from argv, env or stdout.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const expectedPublicKey = "cgkZrRMOHrfapIa48u/fiBh5dTdfMcSv/5mRX5KWaBE="

type asset struct {
	Platform string `json:"platform"`
	URL      string `json:"url"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Root     string `json:"root"`
}
type manifest struct {
	Schema       int     `json:"schema"`
	Version      string  `json:"version"`
	PublishedAt  string  `json:"published_at"`
	ReleaseNotes string  `json:"release_notes"`
	Assets       []asset `json:"assets"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	keyPath := flag.String("key", "", "Private base64 Ed25519 key file")
	win := flag.String("windows", "", "Verified Windows ZIP")
	mac := flag.String("macos", "", "Verified Apple Silicon ZIP")
	version := flag.String("version", "0.3.0-preview", "Release version")
	notes := flag.String("notes", "", "UTF-8 release notes file")
	output := flag.String("output", "", "New signed manifest output file")
	flag.Parse()
	if *keyPath == "" || *win == "" || *mac == "" || *output == "" || !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+-preview$`).MatchString(*version) {
		return errors.New("provide key, windows, macos, output and a valid preview version")
	}
	raw, err := os.ReadFile(*keyPath)
	if err != nil {
		return errors.New("cannot read private signing key")
	}
	private, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(private) != ed25519.PrivateKeySize {
		return errors.New("invalid private signing key")
	}
	if base64.StdEncoding.EncodeToString(private[32:]) != expectedPublicKey {
		return errors.New("private signing key does not match the embedded release public key")
	}
	var releaseNotes string
	if *notes != "" {
		b, e := os.ReadFile(*notes)
		if e != nil {
			return e
		}
		if len(b) > 12000 {
			return errors.New("release notes too large")
		}
		releaseNotes = string(b)
	}
	m := manifest{Schema: 1, Version: *version, PublishedAt: time.Now().UTC().Format(time.RFC3339), ReleaseNotes: releaseNotes}
	for _, input := range []struct{ platform, path string }{{"windows-x64", *win}, {"macos-arm64", *mac}} {
		root := "NexoDesk-" + *version + "-" + input.platform
		if filepath.Base(input.path) != root+".zip" {
			return errors.New("archive filename does not match release version/platform")
		}
		f, e := os.Open(input.path)
		if e != nil {
			return e
		}
		h := sha256.New()
		size, e := io.Copy(h, f)
		f.Close()
		if e != nil {
			return e
		}
		if size <= 0 || size > 1024*1024*1024 {
			return errors.New("invalid archive size")
		}
		m.Assets = append(m.Assets, asset{input.platform, "https://github.com/Mclarenlife/NexoDesk/releases/download/v" + *version + "/" + root + ".zip", hex.EncodeToString(h.Sum(nil)), size, root})
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	signature := ed25519.Sign(private, payload)
	envelope := struct {
		Payload   string `json:"payload"`
		Signature string `json:"signature"`
	}{base64.StdEncoding.EncodeToString(payload), base64.StdEncoding.EncodeToString(signature)}
	body, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(body, '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Println("Signed manifest written; assets:", len(m.Assets), "version:", m.Version)
	return nil
}
