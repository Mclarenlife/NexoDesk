package updates

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
)

func within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
func cleanName(name string) (string, error) {
	if name == "" || len(name) > 1000 || strings.ContainsAny(name, "\\:\x00\r\n") || strings.HasPrefix(name, "/") {
		return "", errors.New("unsafe archive path")
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || path.Clean(trimmed) != trimmed {
		return "", errors.New("non-canonical archive path")
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == ".." || part == "." || strings.TrimRight(part, ". ") != part || len(part) > 240 {
			return "", errors.New("unsafe archive path segment")
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
			return "", errors.New("reserved Windows archive path")
		}
	}
	return trimmed, nil
}
func appRelative(a Asset) string {
	if a.Platform == "macos-arm64" {
		return a.Root + "/NexoDesk.app"
	}
	return a.Root
}

// Extract first validates every entry, then writes only into a newly created
// private staging directory. macOS framework links may refer only inside .app.
func Extract(archive, destination string, a Asset) (string, error) {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer z.Close()
	if len(z.File) == 0 || len(z.File) > MaxFiles {
		return "", errors.New("invalid archive entry count")
	}
	seen := map[string]bool{}
	links := map[string]string{}
	var total uint64
	for _, f := range z.File {
		name, e := cleanName(f.Name)
		if e != nil {
			return "", e
		}
		key := strings.ToLower(name)
		if seen[key] {
			return "", errors.New("duplicate or case-colliding archive paths")
		}
		seen[key] = true
		if f.UncompressedSize64 > uint64(MaxExpandedSize) || total > uint64(MaxExpandedSize)-f.UncompressedSize64 {
			return "", errors.New("expanded archive limit exceeded")
		}
		total += f.UncompressedSize64
		if name == "__MACOSX" || strings.HasPrefix(name, "__MACOSX/") {
			if !f.Mode().IsRegular() && !f.FileInfo().IsDir() {
				return "", errors.New("invalid resource metadata")
			}
			continue
		}
		if name != a.Root && !strings.HasPrefix(name, a.Root+"/") {
			return "", errors.New("archive root does not match signed release")
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			if a.Platform != "macos-arm64" || !strings.HasPrefix(name, appRelative(a)+"/") || f.UncompressedSize64 > 1000 {
				return "", errors.New("archive contains an unsupported link")
			}
			r, e := f.Open()
			if e != nil {
				return "", e
			}
			value, e := io.ReadAll(io.LimitReader(r, 1001))
			_ = r.Close()
			if e != nil || len(value) > 1000 {
				return "", errors.New("invalid archive link")
			}
			link := string(value)
			if link == "" || strings.ContainsAny(link, "\\:\x00\r\n") || path.IsAbs(link) {
				return "", errors.New("absolute archive link is forbidden")
			}
			target := path.Clean(path.Join(path.Dir(name), link))
			if target != appRelative(a) && !strings.HasPrefix(target, appRelative(a)+"/") {
				return "", errors.New("archive link escapes application")
			}
			links[name] = link
		} else if !mode.IsRegular() && !f.FileInfo().IsDir() {
			return "", errors.New("special archive file is forbidden")
		}
	}
	for _, f := range z.File {
		name, _ := cleanName(f.Name)
		for ancestor := path.Dir(name); ancestor != "."; ancestor = path.Dir(ancestor) {
			if _, ok := links[ancestor]; ok {
				return "", errors.New("archive entry traverses a symbolic link")
			}
		}
	}
	if err = os.Mkdir(destination, 0700); err != nil {
		return "", err
	}
	for _, f := range z.File {
		name, _ := cleanName(f.Name)
		if name == "__MACOSX" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		if _, ok := links[name]; ok {
			continue
		}
		target := filepath.Join(destination, filepath.FromSlash(name))
		if !within(destination, target) {
			return "", errors.New("archive escaped staging directory")
		}
		if f.FileInfo().IsDir() {
			if err = os.MkdirAll(target, 0755); err != nil {
				return "", err
			}
			continue
		}
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return "", err
		}
		mode := fs.FileMode(0644)
		if f.Mode().Perm()&0111 != 0 {
			mode = 0755
		}
		out, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if e != nil {
			return "", e
		}
		in, e := f.Open()
		if e != nil {
			_ = out.Close()
			return "", e
		}
		n, e := io.Copy(out, io.LimitReader(in, int64(f.UncompressedSize64)+1))
		if e == nil {
			e = out.Sync()
		}
		closeErr := out.Close()
		_ = in.Close()
		if e != nil || closeErr != nil || uint64(n) != f.UncompressedSize64 {
			return "", errors.New("archive data size or checksum mismatch")
		}
	}
	for name, link := range links {
		target := filepath.Join(destination, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return "", err
		}
		if err = os.Symlink(link, target); err != nil {
			return "", err
		}
	}
	app := filepath.Join(destination, filepath.FromSlash(appRelative(a)))
	if _, err = Snapshot(app); err != nil {
		return "", err
	}
	return app, nil
}

type FileStamp struct {
	Hash      string `json:"sha256,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Mode      uint32 `json:"mode"`
	Link      string `json:"link,omitempty"`
	Directory bool   `json:"directory,omitempty"`
}
type Inventory map[string]FileStamp

func Snapshot(root string) (Inventory, error) {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("application directory is missing or linked")
	}
	result := Inventory{}
	var total int64
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(full string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if full == root {
			return nil
		}
		rel, e := filepath.Rel(root, full)
		if e != nil {
			return e
		}
		name := filepath.ToSlash(rel)
		if _, e = cleanName(name); e != nil {
			return e
		}
		if seen[strings.ToLower(name)] || len(result) >= MaxFiles {
			return errors.New("invalid installation file inventory")
		}
		seen[strings.ToLower(name)] = true
		info, e := entry.Info()
		if e != nil {
			return e
		}
		stamp := FileStamp{Mode: uint32(info.Mode().Perm())}
		if info.Mode()&os.ModeSymlink != 0 {
			link, e := os.Readlink(full)
			if e != nil || filepath.IsAbs(link) {
				return errors.New("invalid installation link")
			}
			target, e := filepath.EvalSymlinks(full)
			if e != nil || !within(root, target) {
				return errors.New("installation link escapes application or loops")
			}
			stamp.Link = link
		} else if info.IsDir() {
			stamp.Directory = true
		} else if info.Mode().IsRegular() {
			if info.Size() < 0 || info.Size() > MaxExpandedSize || total > MaxExpandedSize-info.Size() {
				return errors.New("installation size limit exceeded")
			}
			total += info.Size()
			stamp.Size = info.Size()
			f, e := os.Open(full)
			if e != nil {
				return e
			}
			h := sha256.New()
			n, e := io.Copy(h, io.LimitReader(f, info.Size()+1))
			_ = f.Close()
			if e != nil || n != info.Size() {
				return errors.New("installation changed during verification")
			}
			stamp.Hash = hex.EncodeToString(h.Sum(nil))
		} else {
			return errors.New("installation contains special files")
		}
		result[name] = stamp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
func VerifyInventory(root string, expected Inventory) error {
	got, err := Snapshot(root)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(got, expected) {
		return fmt.Errorf("application integrity check failed")
	}
	return nil
}
