package docker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var validBoxName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,47}$`)

func copyTreeFast(src, dst string) error {
	if runtime.GOOS == "darwin" {
		// APFS copy-on-write clone: near-instant (<0.2s) and zero extra disk blocks until mutated
		if err := exec.Command("cp", "-cR", src, dst).Run(); err == nil {
			return nil
		}
	}
	if err := exec.Command("cp", "-a", src, dst).Run(); err == nil {
		return nil
	}
	if out, err := exec.Command("cp", "-R", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("copy %s -> %s: %w (%s)", src, dst, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Clone copies a box's persistent data (/home/nai, Chromium/wallet profile, extensions)
// into a brand-new box using copy-on-write where supported, allocating fresh ports and
// stripping Chromium singleton locks. Secrets are NOT cloned by default.
func Clone(src, dst string) (*BoxMeta, error) {
	src = strings.TrimSpace(src)
	dst = strings.TrimSpace(dst)
	if !validBoxName.MatchString(dst) {
		return nil, fmt.Errorf("invalid box name %q (use letters, digits, ., _, -)", dst)
	}
	if src == dst {
		return nil, fmt.Errorf("source and destination box names must differ")
	}

	srcMeta, err := LoadMeta(src)
	if err != nil {
		return nil, fmt.Errorf("source box %q not found: %w", src, err)
	}
	srcDir, err := BoxDir(src)
	if err != nil {
		return nil, err
	}
	dstDir, err := BoxDir(dst)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dstDir); err == nil {
		return nil, fmt.Errorf("destination box %q already exists", dst)
	}
	if ContainerStatus(dst) != "none" {
		return nil, fmt.Errorf("container for %q already exists", dst)
	}

	if err := CloneDataDirs(srcDir, dstDir); err != nil {
		_ = os.RemoveAll(dstDir)
		return nil, err
	}

	uiPort, err := FindFreePort(max(6080, srcMeta.UIPort+1))
	if err != nil {
		return nil, err
	}
	cdpPort, err := FindFreePort(max(9222, srcMeta.CDPPort+1))
	if err != nil {
		return nil, err
	}

	dstMeta := BoxMeta{
		Name:        dst,
		Container:   ContainerName(dst),
		UIPort:      uiPort,
		CDPPort:     cdpPort,
		MirrorPorts: append([]string(nil), srcMeta.MirrorPorts...),
		Mounts:      append([]string(nil), srcMeta.Mounts...),
		StartURL:    srcMeta.StartURL,
		Width:       srcMeta.Width,
		Height:      srcMeta.Height,
	}
	if err := SaveMeta(dstMeta); err != nil {
		_ = os.RemoveAll(dstDir)
		return nil, err
	}
	return &dstMeta, nil
}

// CloneDataDirs copies only the box payload subdirs (home, profile, extensions),
// intentionally excluding secrets metadata and cleaning Chromium singleton lock files.
func CloneDataDirs(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	for _, sub := range []string{"home", "profile", "extensions"} {
		s := filepath.Join(srcDir, sub)
		d := filepath.Join(dstDir, sub)
		if _, err := os.Stat(s); os.IsNotExist(err) {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := copyTreeFast(s, d); err != nil {
			return err
		}
	}
	for _, lock := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		_ = os.Remove(filepath.Join(dstDir, "profile", lock))
	}
	return nil
}
